package api

import (
	"net/http"
	"runtime"
	"runtime/pprof"
)

// Diagnostics behind the same bearer as the rest of the API (the container's loopback only).
// They carry sizes, counts and function names, never chat content.
//
//	GET /v1/debug/memory              -> the Go runtime's memory figures, in bytes
//	GET /v1/debug/pprof/{profile}     -> heap | allocs | goroutine (pprof format; ?debug=1 or 2 for text)
func (a *API) debugRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/debug/memory", a.wrap(a.debugMemory))
	mux.HandleFunc("GET /v1/debug/pprof/{profile}", a.wrap(a.debugProfile))
}

func (a *API) debugMemory(w http.ResponseWriter, r *http.Request) error {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	writeJSON(w, http.StatusOK, map[string]any{
		"sys":          m.Sys,          // everything the runtime got from the OS
		"heapSys":      m.HeapSys,      // heap spans obtained from the OS
		"heapInuse":    m.HeapInuse,    // heap spans with at least one object
		"heapAlloc":    m.HeapAlloc,    // live + not yet swept objects
		"heapIdle":     m.HeapIdle,     // heap spans with no objects
		"heapReleased": m.HeapReleased, // idle spans given back to the OS
		"heapObjects":  m.HeapObjects,
		"stackInuse":   m.StackInuse,
		"stackSys":     m.StackSys,
		"mspanSys":     m.MSpanSys,
		"mcacheSys":    m.MCacheSys,
		"buckHashSys":  m.BuckHashSys,
		"gcSys":        m.GCSys,
		"otherSys":     m.OtherSys,
		"nextGC":       m.NextGC,
		"numGC":        m.NumGC,
		"goroutines":   runtime.NumGoroutine(),
		"totalAlloc":   m.TotalAlloc,
	})
	return nil
}

func (a *API) debugProfile(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("profile")
	switch name {
	case "heap", "allocs", "goroutine":
	default:
		return notFound("Profile")
	}
	p := pprof.Lookup(name)
	debug := 0
	switch r.URL.Query().Get("debug") {
	case "1":
		debug = 1
	case "2":
		debug = 2
	}
	if debug == 0 {
		w.Header().Set("Content-Type", "application/octet-stream")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	return p.WriteTo(w, debug)
}
