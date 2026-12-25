package utils

import (
	"bytes"
	"encoding/json"
	"html"
	"html/template"
	"math"
	"math/big"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Masterminds/sprig/v3"
	logger "github.com/sirupsen/logrus"
)

// GetTemplateFuncs will get the template functions
func GetTemplateFuncs() template.FuncMap {
	fm := template.FuncMap{}

	for k, v := range sprig.FuncMap() {
		fm[k] = v
	}

	toInt64 := func(v interface{}) int64 {
		switch x := v.(type) {
		case int:
			return int64(x)
		case int8:
			return int64(x)
		case int16:
			return int64(x)
		case int32:
			return int64(x)
		case int64:
			return x
		case uint:
			return int64(x)
		case uint8:
			return int64(x)
		case uint16:
			return int64(x)
		case uint32:
			return int64(x)
		case uint64:
			return int64(x)
		case float32:
			return int64(x)
		case float64:
			return int64(x)
		default:
			return 0
		}
	}

	toFloat64 := func(v any) float64 {
		switch x := v.(type) {
		case int:
			return float64(x)
		case int8:
			return float64(x)
		case int16:
			return float64(x)
		case int32:
			return float64(x)
		case int64:
			return float64(x)
		case uint:
			return float64(x)
		case uint8:
			return float64(x)
		case uint16:
			return float64(x)
		case uint32:
			return float64(x)
		case uint64:
			return float64(x)
		case float32:
			return float64(x)
		case float64:
			return x
		default:
			return 0
		}
	}

	customFuncs := template.FuncMap{
		"includeHTML":  IncludeHTML,
		"includeJSON":  IncludeJSON,
		"ensNamesJson": EnsNamesJSON,
		"assetVersion": GetAssetVersion,
		"html":         func(x string) template.HTML { return template.HTML(x) },
		"float64":      toFloat64,
		"bigIntCmp":    func(i *big.Int, j int) int { return i.Cmp(big.NewInt(int64(j))) },
		"mod":          func(i, j int) bool { return i%j == 0 },
		"sub":          func(i, j int) int { return i - j },
		"subUI64":      func(i, j uint64) uint64 { return i - j },
		"add":          func(i, j int) int { return i + j },
		"addI64":       func(i, j int64) int64 { return i + j },
		"addUI64":      func(i, j uint64) uint64 { return i + j },
		"addFloat64":   func(i, j float64) float64 { return i + j },
		"mul":          func(i, j float64) float64 { return i * j },
		"div":          func(i, j float64) float64 { return i / j },
		"divInt":       func(i, j int) float64 { return float64(i) / float64(j) },
		"nef":          func(i, j float64) bool { return i != j },
		"gtf":          func(i, j float64) bool { return i > j },
		"ltf":          func(i, j float64) bool { return i < j },
		"inlist":       checkInList,
		"inUint8List":  checkInUint8List,
		"round": func(i float64, n int) float64 {
			return math.Round(i*math.Pow10(n)) / math.Pow10(n)
		},
		"uint64ToTime":                  func(i uint64) time.Time { return time.Unix(int64(i), 0).UTC() },
		"percent":                       func(i float64) float64 { return i * 100 },
		"contains":                      strings.Contains,
		"formatAddCommas":               FormatAddCommas,
		"formatFloat":                   FormatFloat,
		"formatTokenAmount":             FormatTokenAmount,
		"formatBaseFee":                 FormatBaseFee,
		"formatBlobFeeDifference":       FormatBlobFeeDifference,
		"formatTransactionValue":        FormatTransactionValue,
		"formatTransactionFee":          FormatTransactionFee,
		"formatBitlist":                 FormatBitlist,
		"formatBitvectorValidators":     formatBitvectorValidators,
		"formatParticipation":           FormatParticipation,
		"formatEthFromGwei":             FormatETHFromGwei,
		"formatEthFromGweiP":            FormatETHFromGweiP,
		"formatEthFromGweiShort":        FormatETHFromGweiShort,
		"formatFullEthFromGwei":         FormatFullEthFromGwei,
		"formatEthAddCommasFromGwei":    FormatETHAddCommasFromGwei,
		"formatEthWholeFromGwei":        FormatEthWholeFromGwei,
		"formatBytesAmount":             FormatBytesAmount,
		"formatAmount":                  FormatAmount,
		"formatBigAmount":               FormatBigAmount,
		"formatAmountFormatted":         FormatAmountFormatted,
		"formatGwei":                    FormatGweiValue,
		"formatByteAmount":              FormatByteAmount,
		"percentage":                    CalculatePercentage,
		"ethBlockLink":                  FormatEthBlockLink,
		"ethBlockHashLink":              FormatEthBlockHashLink,
		"ethAddressLink":                FormatEthAddressLink,
		"ethAddressLinkBase":            FormatEthAddressLinkBase,
		"ethTransactionLinkBase":        FormatEthTransactionLinkBase,
		"ethTransactionLink":            FormatEthTransactionLink,
		"formatEthAddress":              FormatEthAddress,
		"formatPubKey":                  FormatPubKey,
		"formatEthAddressShort":         FormatEthAddressShort,
		"formatEthAddressShortLink":     FormatEthAddressShortLink,
		"formatEthAddressFull":          FormatEthAddressFull,
		"formatEthAddressFullLink":      FormatEthAddressFullLink,
		"formatHexBytes":                FormatHexBytes,
		"formatHexBytesShort":           FormatHexBytesShort,
		"formatWeiAmount":               FormatWeiAmount,
		"formatWeiDeltaAmount":          FormatWeiDeltaAmount,
		"formatNFTTokenID":              FormatNFTTokenID,
		"formatEthHashShort":            FormatEthHashShort,
		"formatContractCreationLink":    FormatContractCreationLink,
		"formatValidator":               FormatValidator,
		"formatValidatorWithIndex":      FormatValidatorWithIndex,
		"formatValidatorNameWithIndex":  FormatValidatorNameWithIndex,
		"formatProposerWithBuildSource": FormatProposerWithBuildSource,
		"formatUpgradeMarker":           FormatUpgradeMarker,
		"formatSlashedValidator":        FormatSlashedValidator,
		"formatBuilder":                 FormatBuilder,
		"formatBuilderWithIndex":        FormatBuilderWithIndex,
		"formatInactiveBuilder":         FormatInactiveBuilder,
		"formatBuilderWithURL":          FormatBuilderWithURL,
		"formatBuilderWithIndexAndURL":  FormatBuilderWithIndexAndURL,
		"formatWithdawalCredentials":    FormatWithdawalCredentials,
		"formatRecentTimeShort":         FormatRecentTimeShort,
		"formatArrivalMs":               FormatArrivalMs,
		"formatGraffiti":                FormatGraffiti,
		"formatSlotStatusTooltip":       FormatSlotStatusTooltip,
		"formatRecvDelay":               FormatRecvDelay,
		"formatPercentageAlert":         formatPercentageAlert,
		"formatAlertNumber":             formatAlertNumber,
		"isSystemContract":              IsSystemContract,
		"getSystemContractName":         GetSystemContractName,
		"calculateBalanceDiff":          CalculateBalanceDiff,
		"bitwiseAnd":                    func(a, b interface{}) int64 { return toInt64(a) & toInt64(b) },
		"formatByteSize": func(v any) template.HTML {
			n := toInt64(v)
			if n < 0 {
				return template.HTML("N/A")
			}
			return FormatByteAmount(uint64(n))
		},
		"formatNumber": func(v any) template.HTML { return FormatAddCommas(uint64(toInt64(v))) },
		"pct": func(a, b any) float64 {
			af := toFloat64(a)
			bf := toFloat64(b)
			if bf == 0 {
				return 0
			}
			return af / bf * 100
		},
	}

	for k, v := range customFuncs {
		fm[k] = v
	}

	return fm
}

func checkInList(item, list string) bool {
	items := strings.Split(list, ",")
	for _, i := range items {
		if i == item {
			return true
		}
	}
	return false
}

// checkInUint8List reports whether item is contained in list. It is used by
// templates to render multi-select filters whose selected values are stored
// as a uint8 slice in the page model.
func checkInUint8List(list []uint8, item uint64) bool {
	for _, v := range list {
		if uint64(v) == item {
			return true
		}
	}

	return false
}

// IncludeHTML adds html to the page
func IncludeHTML(path string) template.HTML {
	b, err := os.ReadFile(path)
	if err != nil {
		logger.Printf("includeHTML - error reading file: %v", err)
		return ""
	}
	return template.HTML(string(b))
}

// IncludeJSON adds json to the page
func IncludeJSON(obj any, escapeHTML bool) template.HTML {
	b, err := json.Marshal(obj)
	if err != nil {
		logger.Printf("includeJSON - error marshalling json: %v", err)
		return ""
	}

	s := string(b)
	if escapeHTML {
		s = html.EscapeString(s)
	}
	return template.HTML(s)
}

// ensNamesProvider is implemented by page models that embed models.EnsNameData. The
// return type is `any` (concretely map[string][]models.EnsNameEntry) because utils is
// imported by types/models and must not import it back.
type ensNamesProvider interface {
	EnsNamesForJS() any
}

// EnsNamesJSON returns a page model's embedded ENS names as an address->entries map for
// the client-side address swap and name callouts. It returns the Go value (not a
// pre-marshaled string) so html/template JSON-encodes it exactly once inside the
// <script> block — returning a marshaled string there would be double-encoded. Empty
// map for models without names.
func EnsNamesJSON(data any) any {
	if provider, ok := data.(ensNamesProvider); ok {
		return provider.EnsNamesForJS()
	}
	return map[string]any{}
}

func GraffitiToString(graffiti []byte) string {
	s := strings.Map(fixUtf, string(bytes.Trim(graffiti, "\x00")))
	s = strings.Replace(s, "\u0000", "", -1) // remove 0x00 bytes as it is not supported in postgres

	if !utf8.ValidString(s) {
		return "INVALID_UTF8_STRING"
	}

	return s
}

// FormatGraffitiString formats (and escapes) the graffiti
func FormatGraffitiString(graffiti string) string {
	return strings.Map(fixUtf, template.HTMLEscapeString(graffiti))
}

func fixUtf(r rune) rune {
	if r == utf8.RuneError {
		return -1
	}
	return r
}
