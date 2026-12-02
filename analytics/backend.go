package analytics

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dtypes "github.com/ethpandaops/dora/types"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

var (
	// ErrObjectNotFound is returned when the requested key does not exist.
	ErrObjectNotFound = errors.New("analytics object not found")
	// ErrPreconditionFailed is returned by PutIfMatch when the object's ETag changed concurrently.
	ErrPreconditionFailed = errors.New("analytics object precondition failed")
)

// ObjectInfo describes one stored object returned by ObjectStore.List.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// ObjectStore abstracts S3 and local filesystem storage for immutable Parquet data files
// and ETag-guarded manifest commits.
type ObjectStore interface {
	Engine() string
	Prefix() string
	Put(ctx context.Context, key string, data []byte, contentType string) (etag string, err error)
	// PutIfMatch writes data only if the current object's ETag matches expectedETag
	// (or only if the object does not yet exist when expectedETag == "").
	PutIfMatch(ctx context.Context, key string, data []byte, contentType string, expectedETag string) (etag string, err error)
	Get(ctx context.Context, key string) (data []byte, etag string, err error)
	// GetIfChanged fetches key only if its ETag differs from knownETag.
	// Returns changed=false with nil data/err when the object is unchanged.
	GetIfChanged(ctx context.Context, key string, knownETag string) (data []byte, etag string, changed bool, err error)
	// GetRange fetches [offset, offset+length) bytes from key via HTTP Range / ReadAt.
	GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error)
	// OpenRange streams [offset, offset+length) bytes from key without buffering the full range in RAM.
	OpenRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) ([]ObjectInfo, error)
	Close() error
}

// LocalStore persists Parquet and manifest files under a local directory using fsync + atomic rename.
type LocalStore struct {
	root string
	mu   sync.Mutex
}

// NewLocalStore initializes a local filesystem ObjectStore at root.
func NewLocalStore(root string) (*LocalStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("analytics localPath is required for local engine")
	}
	clean := filepath.Clean(root)
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return nil, fmt.Errorf("create analytics directory %s: %w", clean, err)
	}
	return &LocalStore{root: clean}, nil
}

func (s *LocalStore) Engine() string { return "local" }
func (s *LocalStore) Prefix() string { return s.root }
func (s *LocalStore) Close() error   { return nil }

func (s *LocalStore) fullPath(key string) (string, error) {
	cleanKey := path.Clean("/" + key)
	rel := strings.TrimPrefix(cleanKey, "/")
	if rel == "" || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("invalid object key %q", key)
	}
	return filepath.Join(s.root, filepath.FromSlash(rel)), nil
}

func localETag(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func (s *LocalStore) putAtomic(dst string, data []byte) (string, error) {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create parent dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".analytics-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return "", fmt.Errorf("rename temp file to %s: %w", dst, err)
	}
	cleanup = false
	return localETag(data), nil
}

func (s *LocalStore) Put(_ context.Context, key string, data []byte, _ string) (string, error) {
	dst, err := s.fullPath(key)
	if err != nil {
		return "", err
	}
	return s.putAtomic(dst, data)
}

func (s *LocalStore) PutIfMatch(_ context.Context, key string, data []byte, _ string, expectedETag string) (string, error) {
	dst, err := s.fullPath(key)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := os.ReadFile(dst)
	if errors.Is(err, os.ErrNotExist) {
		if expectedETag != "" {
			return "", ErrPreconditionFailed
		}
	} else if err != nil {
		return "", err
	} else {
		if expectedETag == "" || localETag(existing) != expectedETag {
			return "", ErrPreconditionFailed
		}
	}

	return s.putAtomic(dst, data)
}

func (s *LocalStore) Get(_ context.Context, key string) ([]byte, string, error) {
	dst, err := s.fullPath(key)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", ErrObjectNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return data, localETag(data), nil
}

func (s *LocalStore) GetIfChanged(ctx context.Context, key string, knownETag string) ([]byte, string, bool, error) {
	data, etag, err := s.Get(ctx, key)
	if err != nil {
		return nil, "", false, err
	}
	if knownETag != "" && etag == knownETag {
		return nil, etag, false, nil
	}
	return data, etag, true, nil
}

func (s *LocalStore) GetRange(_ context.Context, key string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("invalid range offset=%d length=%d", offset, length)
	}
	if length == 0 {
		return []byte{}, nil
	}
	dst, err := s.fullPath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrObjectNotFound
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

type sectionReadCloser struct {
	*io.SectionReader
	io.Closer
}

func (s *LocalStore) OpenRange(_ context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("invalid range offset=%d length=%d", offset, length)
	}
	if length == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	dst, err := s.fullPath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrObjectNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sectionReadCloser{
		SectionReader: io.NewSectionReader(f, offset, length),
		Closer:        f,
	}, nil
}

func (s *LocalStore) Delete(_ context.Context, key string) error {
	dst, err := s.fullPath(key)
	if err != nil {
		return err
	}
	err = os.Remove(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *LocalStore) List(_ context.Context, prefix string) ([]ObjectInfo, error) {
	searchDir, err := s.fullPath(prefix)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(searchDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}

	var objects []ObjectInfo
	err = filepath.WalkDir(searchDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		objects = append(objects, ObjectInfo{
			Key:          filepath.ToSlash(rel),
			Size:         fi.Size(),
			LastModified: fi.ModTime().UTC(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return objects, nil
}

// S3Store persists Parquet files and manifests to an S3-compatible bucket using minio-go.
type S3Store struct {
	client     *minio.Client
	bucket     string
	pathPrefix string

	getCount   atomic.Int64
	rangeCount atomic.Int64
	putCount   atomic.Int64
	delCount   atomic.Int64
	getBytes   atomic.Int64
	putBytes   atomic.Int64
}

// ResolveS3Config merges AnalyticsS3Config overrides on top of BlockDb.S3 defaults.
func ResolveS3Config(cfg dtypes.AnalyticsS3Config, fallback dtypes.S3BlockDBConfig) dtypes.S3BlockDBConfig {
	resolved := fallback
	if cfg.Endpoint != "" {
		resolved.Endpoint = cfg.Endpoint
	}
	if cfg.Secure != nil {
		resolved.Secure = *cfg.Secure
	}
	if cfg.Bucket != "" {
		resolved.Bucket = cfg.Bucket
	}
	if cfg.Region != "" {
		resolved.Region = cfg.Region
	}
	if cfg.AccessKey != "" {
		resolved.AccessKey = cfg.AccessKey
	}
	if cfg.SecretKey != "" {
		resolved.SecretKey = cfg.SecretKey
	}
	if cfg.Path != "" {
		resolved.Path = cfg.Path
	} else {
		base := strings.Trim(fallback.Path, "/")
		if base != "" {
			resolved.Path = path.Join(base, "analytics")
		} else {
			resolved.Path = "analytics"
		}
	}
	return resolved
}

// NewS3Store initializes an S3-backed ObjectStore using minio-go.
func NewS3Store(ctx context.Context, cfg dtypes.S3BlockDBConfig) (*S3Store, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, errors.New("analytics s3 endpoint and bucket are required")
	}

	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: bool(cfg.Secure),
		Region: cfg.Region,
	})
	if err != nil {
		return nil, fmt.Errorf("create analytics s3 client: %w", err)
	}

	exists, err := client.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("check analytics s3 bucket %s: %w", cfg.Bucket, err)
	}
	if !exists {
		return nil, fmt.Errorf("analytics s3 bucket %s does not exist", cfg.Bucket)
	}

	return &S3Store{
		client:     client,
		bucket:     cfg.Bucket,
		pathPrefix: strings.Trim(cfg.Path, "/"),
	}, nil
}

func (s *S3Store) Engine() string { return "s3" }
func (s *S3Store) Prefix() string {
	if s.pathPrefix == "" {
		return "s3://" + s.bucket
	}
	return fmt.Sprintf("s3://%s/%s", s.bucket, s.pathPrefix)
}
func (s *S3Store) Close() error { return nil }

func (s *S3Store) fullKey(key string) string {
	clean := strings.TrimPrefix(path.Clean("/"+key), "/")
	if s.pathPrefix == "" {
		return clean
	}
	return path.Join(s.pathPrefix, clean)
}

func (s *S3Store) trimPrefix(fullKey string) string {
	if s.pathPrefix == "" {
		return strings.TrimPrefix(fullKey, "/")
	}
	return strings.TrimPrefix(strings.TrimPrefix(fullKey, s.pathPrefix), "/")
}

func normalizeETag(etag string) string {
	return strings.Trim(strings.TrimSpace(etag), "\"")
}

func (s *S3Store) Put(ctx context.Context, key string, data []byte, contentType string) (string, error) {
	if contentType == "" {
		contentType = "application/vnd.apache.parquet"
	}
	fullKey := s.fullKey(key)
	info, err := s.client.PutObject(ctx, s.bucket, fullKey, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return "", err
	}
	s.putCount.Add(1)
	s.putBytes.Add(int64(len(data)))
	return normalizeETag(info.ETag), nil
}

func (s *S3Store) PutIfMatch(ctx context.Context, key string, data []byte, contentType string, expectedETag string) (string, error) {
	if contentType == "" {
		contentType = "application/json"
	}
	opts := minio.PutObjectOptions{
		ContentType: contentType,
	}
	if expectedETag == "" {
		opts.SetMatchETagExcept("*")
	} else {
		opts.SetMatchETag(normalizeETag(expectedETag))
	}

	fullKey := s.fullKey(key)
	info, err := s.client.PutObject(ctx, s.bucket, fullKey, bytes.NewReader(data), int64(len(data)), opts)
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.StatusCode == http.StatusPreconditionFailed ||
			errResp.StatusCode == http.StatusConflict ||
			(expectedETag != "" && (errResp.StatusCode == http.StatusNotFound || errResp.Code == "NoSuchKey")) ||
			errResp.Code == "PreconditionFailed" ||
			errResp.Code == "ConditionalRequestConflict" {
			return "", ErrPreconditionFailed
		}
		if errResp.StatusCode == http.StatusNotImplemented || errResp.Code == "NotImplemented" {
			return "", fmt.Errorf("s3 endpoint does not support conditional PutObject (If-Match/If-None-Match): %w", err)
		}
		return "", err
	}
	s.putCount.Add(1)
	s.putBytes.Add(int64(len(data)))
	return normalizeETag(info.ETag), nil
}

func (s *S3Store) Get(ctx context.Context, key string) ([]byte, string, error) {
	data, etag, _, err := s.getWithOptions(ctx, key, minio.GetObjectOptions{})
	return data, etag, err
}

func (s *S3Store) GetIfChanged(ctx context.Context, key string, knownETag string) ([]byte, string, bool, error) {
	opts := minio.GetObjectOptions{}
	if knownETag != "" {
		if err := opts.SetMatchETagExcept(normalizeETag(knownETag)); err != nil {
			return nil, "", false, err
		}
	}
	data, etag, notModified, err := s.getWithOptions(ctx, key, opts)
	if err != nil {
		return nil, "", false, err
	}
	if notModified {
		return nil, knownETag, false, nil
	}
	return data, etag, true, nil
}

func (s *S3Store) getWithOptions(ctx context.Context, key string, opts minio.GetObjectOptions) ([]byte, string, bool, error) {
	fullKey := s.fullKey(key)
	obj, err := s.client.GetObject(ctx, s.bucket, fullKey, opts)
	if err != nil {
		return nil, "", false, err
	}
	defer obj.Close()

	data, err := io.ReadAll(obj)
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.StatusCode == http.StatusNotModified || errResp.Code == "NotModified" {
			return nil, "", true, nil
		}
		if errResp.Code == "NoSuchKey" || errResp.StatusCode == http.StatusNotFound {
			return nil, "", false, ErrObjectNotFound
		}
		return nil, "", false, err
	}
	st, stErr := obj.Stat()
	if stErr != nil {
		return nil, "", false, fmt.Errorf("stat analytics s3 object %s: %w", key, stErr)
	}
	etag := normalizeETag(st.ETag)
	if etag == "" {
		return nil, "", false, fmt.Errorf("analytics s3 object %s returned empty ETag", key)
	}
	s.getCount.Add(1)
	s.getBytes.Add(int64(len(data)))
	return data, etag, false, nil
}

func (s *S3Store) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("invalid range offset=%d length=%d", offset, length)
	}
	if length == 0 {
		return []byte{}, nil
	}

	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(offset, offset+length-1); err != nil {
		return nil, err
	}

	fullKey := s.fullKey(key)
	obj, err := s.client.GetObject(ctx, s.bucket, fullKey, opts)
	if err != nil {
		return nil, err
	}
	defer obj.Close()

	data, err := io.ReadAll(obj)
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.Code == "NoSuchKey" || errResp.StatusCode == http.StatusNotFound {
			return nil, ErrObjectNotFound
		}
		return nil, err
	}
	s.rangeCount.Add(1)
	s.getBytes.Add(int64(len(data)))
	return data, nil
}

func (s *S3Store) OpenRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("invalid range offset=%d length=%d", offset, length)
	}
	if length == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}

	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(offset, offset+length-1); err != nil {
		return nil, err
	}

	fullKey := s.fullKey(key)
	obj, err := s.client.GetObject(ctx, s.bucket, fullKey, opts)
	if err != nil {
		return nil, err
	}
	s.rangeCount.Add(1)
	return obj, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	fullKey := s.fullKey(key)
	err := s.client.RemoveObject(ctx, s.bucket, fullKey, minio.RemoveObjectOptions{})
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.Code == "NoSuchKey" || errResp.StatusCode == http.StatusNotFound {
			return nil
		}
		return err
	}
	s.delCount.Add(1)
	return nil
}

func (s *S3Store) List(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	fullPrefix := s.fullKey(prefix)
	if fullPrefix != "" && !strings.HasSuffix(fullPrefix, "/") {
		fullPrefix += "/"
	}

	var objects []ObjectInfo
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix:    fullPrefix,
		Recursive: true,
	}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		objects = append(objects, ObjectInfo{
			Key:          s.trimPrefix(obj.Key),
			Size:         obj.Size,
			LastModified: obj.LastModified.UTC(),
		})
	}
	return objects, nil
}
