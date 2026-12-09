package handlers

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aura/internal/logs"
	"aura/internal/services"
	"aura/internal/timezone"
)

const logsDateLayout = "2006-01-02 15:04"

type logsFilterView struct {
	Unit     string
	AuraOnly bool
	Search   string
	Priority string
	Lines    int
	Order    string
	From     string
	To       string
}

type logsListData struct {
	Entries        []logs.Entry
	JournalMissing bool
	Error          string
}

type logsIndexData struct {
	List   logsListData
	Units  []string
	Filter logsFilterView
	Clock  string
	Now    string
}

func parseLogsFilter(r *http.Request) (logs.Filter, logsFilterView) {
	q := r.URL.Query()
	view := logsFilterView{
		Search:   logs.NormalizeSearch(q.Get("q")),
		Lines:    logs.NormalizeLines(atoiDefault(q.Get("lines"), 200)),
		Order:    "newest",
		Priority: "",
	}
	filter := logs.Filter{
		Search:   view.Search,
		Lines:    view.Lines,
		Priority: -1,
		Newest:   true,
	}
	if unit := strings.TrimSpace(q.Get("unit")); logs.ValidUnit(unit) {
		view.Unit = unit
		filter.Unit = unit
	}
	if q.Get("source") == "aura" {
		view.AuraOnly = true
		view.Unit = services.ProtectedName + ".service"
		filter.Unit = view.Unit
	}
	if priority, err := strconv.Atoi(q.Get("priority")); err == nil && priority >= 0 && priority <= 7 {
		view.Priority = strconv.Itoa(priority)
		filter.Priority = priority
	}
	if q.Get("order") == "oldest" {
		view.Order = "oldest"
		filter.Newest = false
	}
	if from, err := time.ParseInLocation(logsDateLayout, q.Get("from"), timezone.Location()); err == nil {
		view.From = from.Format(logsDateLayout)
		filter.Since = from
	}
	if to, err := time.ParseInLocation(logsDateLayout, q.Get("to"), timezone.Location()); err == nil {
		to = to.Add(time.Minute - time.Second)
		view.To = to.Format(logsDateLayout)
		filter.Until = to
	}
	return filter, view
}

func atoiDefault(value string, fallback int) int {
	number, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return number
}

func loadLogsList(filter logs.Filter) logsListData {
	data := logsListData{}
	entries, err := logs.Query(filter)
	switch {
	case errors.Is(err, logs.ErrJournalMissing):
		data.JournalMissing = true
	case err != nil:
		log.Printf("query logs: %v", err)
		data.Error = "Unable to read the system journal. Check that Aura has permission to run journalctl."
	default:
		data.Entries = entries
	}
	return data
}

func (h *Handlers) LogsIndex(w http.ResponseWriter, r *http.Request) {
	filter, view := parseLogsFilter(r)
	data := logsIndexData{
		List:   loadLogsList(filter),
		Units:  logs.Units(),
		Filter: view,
		Clock:  timezone.Clock(),
		Now:    timezone.Now().Format(logsDateLayout),
	}
	h.render(w, http.StatusOK, "logs/index.html", page{
		Title:  "Logs",
		Active: "logs",
		Data:   data,
	})
}

func (h *Handlers) LogsList(w http.ResponseWriter, r *http.Request) {
	filter, _ := parseLogsFilter(r)
	w.Header().Set("X-Logs-List", "1")
	h.render(w, http.StatusOK, "logs_list", loadLogsList(filter))
}
