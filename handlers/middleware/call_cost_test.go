package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
)

func TestCallCostMiddlewareMatchesRouteTemplate(t *testing.T) {
	SetEndpointCost("/api/v1/slot/{slotOrHash}/arrival", 2)
	SetEndpointCost("/api/v1/epochs", 3)

	router := mux.NewRouter().PathPrefix("/api").Subrouter()
	router.Use(CallCostMiddleware)

	var got int

	handler := func(_ http.ResponseWriter, r *http.Request) { got = GetCallCost(r) }
	router.HandleFunc("/v1/slot/{slotOrHash}/arrival", handler)
	router.HandleFunc("/v1/slot/{slotOrHash}", handler)
	router.HandleFunc("/v1/epochs", handler)

	for path, want := range map[string]int{
		"/api/v1/slot/123/arrival": 2,
		"/api/v1/slot/123":         1,
		"/api/v1/epochs":           3,
	} {
		got = 0
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))

		if got != want {
			t.Errorf("%s: call cost %d, want %d", path, got, want)
		}
	}
}
