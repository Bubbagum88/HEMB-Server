package web

import (
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/Bubbagum88/hemb-server/internal/events"
)

// The History tab: HEMB's record of changes and checks (internal/events), read from the disk each time, so it also
// shows what a terminal command or an earlier run of this page did.

func historyQuery(r *http.Request) (events.Query, error) {
	v := r.URL.Query()
	q := events.Query{Words: v.Get("q"), Kind: v.Get("kind"), Job: v.Get("job")}
	var err error
	if b := v.Get("before"); b != "" {
		q.Before, err = time.Parse(time.RFC3339Nano, b)
	}
	return q, err
}

// handleHistory: GET ?q=&kind=&job=&before=&limit= answers a page of entries, newest first.
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	q, err := historyQuery(r)
	if err != nil {
		http.Error(w, "before: "+err.Error(), http.StatusBadRequest)
		return
	}
	q.Limit = 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 500 {
		q.Limit = n
	}
	list, more, err := events.Find(q)
	if err != nil {
		http.Error(w, "couldn't read the history: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []events.Event{}
	}
	writeJSON(w, map[string]any{"events": list, "more": more, "problem": events.Problem()})
}

// handleHistoryExport: the same choice of entries, all of them, as a file: ?format=csv (a spreadsheet) or json.
func (s *Server) handleHistoryExport(w http.ResponseWriter, r *http.Request) {
	q, err := historyQuery(r)
	if err != nil {
		http.Error(w, "before: "+err.Error(), http.StatusBadRequest)
		return
	}
	name := "hemb-history-" + time.Now().Format("2006-01-02")
	write := events.WriteCSV
	if r.URL.Query().Get("format") == "json" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		name += ".jsonl"
		write = events.WriteJSON
	} else {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		name += ".csv"
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if err := write(w, q); err != nil { // part of it may be out already: break the download, so it isn't taken for whole
		log.Printf("the history's export: %v", err)
		panic(http.ErrAbortHandler)
	}
}
