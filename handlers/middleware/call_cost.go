package middleware

import (
	"context"
	"net/http"
	"sync"

	"github.com/gorilla/mux"
)

type callCostKey string

const (
	contextKeyCallCost callCostKey = "call_cost"
)

var (
	endpointCosts = make(map[string]int)
	costMutex     sync.RWMutex
)

// SetEndpointCost sets the call cost for an endpoint, keyed by its route path template
func SetEndpointCost(path string, cost int) {
	costMutex.Lock()
	defer costMutex.Unlock()
	endpointCosts[path] = cost
}

// CallCostMiddleware sets call costs based on endpoint mapping
func CallCostMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		if route := mux.CurrentRoute(r); route != nil {
			if template, err := route.GetPathTemplate(); err == nil {
				path = template
			}
		}

		costMutex.RLock()
		cost, exists := endpointCosts[path]
		costMutex.RUnlock()

		if !exists {
			cost = 1 // Default cost
		}

		// Store cost in request context for rate limiting middleware
		ctx := context.WithValue(r.Context(), contextKeyCallCost, cost)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// GetCallCost extracts the call cost from request context, defaults to 1
func GetCallCost(r *http.Request) int {
	if cost, ok := r.Context().Value(contextKeyCallCost).(int); ok {
		return cost
	}
	return 1 // Default cost for endpoints without explicit cost
}
