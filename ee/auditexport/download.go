package auditexport

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/paging"
)

// fileWriter writes events to a file of one format.
type fileWriter interface {
	write([]audit.Entry) error
	end() error
}

// download sends the events the audit log's filters select, as one file. It
// reads them a page at a time, so a slow client never holds a database
// connection and the log's size never matters to memory.
func (h *handler) download(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	contentType := map[string]string{"csv": "text/csv; charset=utf-8", "json": "application/json"}[format]
	if contentType == "" {
		h.host.Respond(w, r, 0, nil, apperr.BadRequest("format must be csv or json"))
		return
	}
	q, err := h.host.AuditQuery(r)
	if err != nil {
		h.host.Respond(w, r, 0, nil, err)
		return
	}
	q.Query = paging.Query{Limit: paging.MaxLimit}
	page, err := h.log.List(r.Context(), q)
	if err != nil {
		h.host.Respond(w, r, 0, nil, err)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="toggler-audit-%s.%s"`, time.Now().UTC().Format(time.DateOnly), format))
	w.Header().Set("Cache-Control", "no-store")
	var out fileWriter = &jsonFile{w: w}
	if format == "csv" {
		out = newCSVFile(w)
	}
	for {
		if err = out.write(page.Items); err != nil || page.NextCursor == nil {
			break
		}
		q.Cursor = *page.NextCursor
		if page, err = h.log.List(r.Context(), q); err != nil {
			break
		}
	}
	if err == nil {
		err = out.end()
	}
	if err != nil {
		// The status is already sent. Cut the connection, so what arrived
		// isn't taken for the whole log.
		if r.Context().Err() == nil {
			h.streamer.logger.Error("audit download failed", "err", err)
		}
		panic(http.ErrAbortHandler)
	}
}

// jsonFile writes an array with one event per line.
type jsonFile struct {
	w     io.Writer
	begun bool
}

func (f *jsonFile) write(events []audit.Entry) error {
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		sep := "[\n"
		if f.begun {
			sep = ",\n"
		}
		f.begun = true
		if _, err := io.WriteString(f.w, sep+string(line)); err != nil {
			return err
		}
	}
	return nil
}

func (f *jsonFile) end() error {
	last := "\n]\n"
	if !f.begun {
		last = "[]\n"
	}
	_, err := io.WriteString(f.w, last)
	return err
}

type csvFile struct{ w *csv.Writer }

func newCSVFile(w io.Writer) *csvFile {
	f := &csvFile{csv.NewWriter(w)}
	// A failed write is remembered, and reported by the next flush.
	_ = f.w.Write([]string{
		"id", "created_at", "actor_type", "actor_id", "actor", "action", "target_type", "target_id",
		"project", "environment", "emergency", "reason", "before", "after",
	})
	return f
}

func (f *csvFile) write(events []audit.Entry) error {
	for _, e := range events {
		actorID := ""
		if e.Actor.ID != nil {
			actorID = e.Actor.ID.String()
		}
		_ = f.w.Write([]string{
			e.ID.String(), e.CreatedAt.UTC().Format(time.RFC3339Nano), string(e.Actor.Type), actorID, notFormula(e.Actor.Display),
			e.Action, e.Target.Type, e.Target.ID.String(), str(e.Project), str(e.Environment),
			fmt.Sprint(e.Emergency), notFormula(str(e.Reason)), string(e.Before), string(e.After),
		})
	}
	return f.end()
}

func (f *csvFile) end() error {
	f.w.Flush()
	return f.w.Error()
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// notFormula keeps a spreadsheet from running text that a user typed.
func notFormula(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
