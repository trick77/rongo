package logstore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/store/storetest"
)

// seeded is an attached store over n INFO records "m1".."mn", every third one WARN, every fifth ERROR, ids 1..n.
func seeded(t *testing.T, n int) *Store {
	t.Helper()
	db := storetest.Open(t, 4)
	for i := 1; i <= n; i++ {
		level := "INFO"
		switch {
		case i%5 == 0:
			level = "ERROR"
		case i%3 == 0:
			level = "WARN"
		}
		if _, err := db.Exec(`INSERT INTO log_records (at, level, msg, attrs) VALUES (?, ?, ?, ?)`,
			format(fixed.Add(time.Duration(i)*time.Second)), level, fmt.Sprintf("m%d", i),
			fmt.Sprintf(`{"repo":"r%d","path":"C:\\dir \"%d\""}`, i%2, i)); err != nil {
			t.Fatal(err)
		}
	}
	s := newStore(Options{})
	s.Attach(context.Background(), db)
	t.Cleanup(s.Close)
	return s
}

type page struct {
	Records []struct {
		ID    int64             `json:"id"`
		At    time.Time         `json:"at"`
		Level string            `json:"level"`
		Msg   string            `json:"msg"`
		Attrs map[string]string `json:"attrs"`
	} `json:"records"`
	More bool `json:"more"`
}

func get(t *testing.T, s *Store, query string) (int, page, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/logs?"+query, nil))
	var p page
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatalf("decode %s: %v", w.Body, err)
		}
	}
	return w.Code, p, w.Body.String()
}

func ids(p page) string {
	var out []string
	for _, r := range p.Records {
		out = append(out, fmt.Sprint(r.ID))
	}
	return strings.Join(out, ",")
}

func TestServeHTTP_paging(t *testing.T) {
	s := seeded(t, 7)
	cases := []struct {
		query, ids string
		more       bool
	}{
		{"limit=3", "7,6,5", true},
		{"limit=3&before=5", "4,3,2", true},
		{"limit=3&before=3", "2,1", false},
		{"limit=3&after=2", "3,4,5", true},
		{"limit=3&after=5", "6,7", false},
		{"after=7", "", false},
		{"limit=0", "7", true},
		{"level=warn", "6,5,3", false},
		{"level=error", "5", false},
		{"level=info&limit=2", "7,6", true},
		{"q=M3", "3", false},
		{"q=r1&limit=2", "7,5", true},
		{`q=dir+"4"`, "4", false},
		{"before=4&after=1", "2,3", false},
		{"limit=3&after=0", "1,2,3", true},
		{"level=WARN", "6,5,3", false},
		{"level=Warning", "6,5,3", false},
	}
	for _, c := range cases {
		code, p, body := get(t, s, c.query)
		if code != http.StatusOK {
			t.Errorf("%s: %d %s", c.query, code, body)
			continue
		}
		if ids(p) != c.ids || p.More != c.more {
			t.Errorf("%s: ids %q more %v, want %q %v", c.query, ids(p), p.More, c.ids, c.more)
		}
	}
	_, p, _ := get(t, s, "limit=1")
	r := p.Records[0]
	if r.Level != "INFO" || r.Msg != "m7" || r.Attrs["repo"] != "r1" || !r.At.Equal(fixed.Add(7*time.Second)) {
		t.Errorf("record = %+v", r)
	}
}

func TestServeHTTP_limitClampedToMax(t *testing.T) {
	s := seeded(t, maxLimit+2)
	_, p, _ := get(t, s, "limit=100000")
	if len(p.Records) != maxLimit || !p.More {
		t.Errorf("got %d records more=%v, want %d true", len(p.Records), p.More, maxLimit)
	}
	_, p, _ = get(t, s, "")
	if len(p.Records) != defaultLimit {
		t.Errorf("default page = %d, want %d", len(p.Records), defaultLimit)
	}
}

func TestServeHTTP_badParams(t *testing.T) {
	s := seeded(t, 1)
	for _, q := range []string{"level=debug", "before=-1", "after=x", "limit=many"} {
		if code, _, body := get(t, s, q); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", q, code, body)
		}
	}
}

func TestServeHTTP_onlyReads(t *testing.T) {
	s := seeded(t, 1)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/logs", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", w.Code)
	}
}

// A thread's page is its newest records, read oldest first like a log.
func TestThreadPage_newestRecordsAscending(t *testing.T) {
	s := threadSeeded(t, "7", "7", "70", "7", "", "7")
	p, err := s.ThreadPage(context.Background(), "7", 3)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, r := range p.Records {
		got = append(got, r.ID)
	}
	if fmt.Sprint(got) != "[2 4 6]" || !p.More {
		t.Errorf("ids %v more %v, want [2 4 6] true", got, p.More)
	}
	if p.Records[0].Msg != "m2" || p.Records[0].Attrs["thread"] != "7" {
		t.Errorf("record = %+v", p.Records[0])
	}
	p, _ = s.ThreadPage(context.Background(), "7", 4)
	if len(p.Records) != 4 || p.More {
		t.Errorf("all four: %d records more %v", len(p.Records), p.More)
	}
}

// An empty thread is no filter at all to List; it must read as no records,
// never as the whole log.
func TestThreadPage_emptyThreadIsAnEmptyPage(t *testing.T) {
	s := threadSeeded(t, "7", "", "", "8")
	p, err := s.ThreadPage(context.Background(), "", 3)
	if err != nil || p.Records == nil || len(p.Records) != 0 || p.More {
		t.Errorf("page %+v err %v, want an empty non-nil page", p, err)
	}
}

func TestThreadPage_beforeAttachIsEmpty(t *testing.T) {
	p, err := newStore(Options{}).ThreadPage(context.Background(), "7", 3)
	if err != nil || p.Records == nil || len(p.Records) != 0 || p.More {
		t.Errorf("page %+v err %v, want an empty non-nil page", p, err)
	}
}

func TestServeHTTP_beforeAttachIsAnEmptyPage(t *testing.T) {
	code, p, body := get(t, newStore(Options{}), "")
	if code != http.StatusOK || len(p.Records) != 0 || p.More || !strings.Contains(body, `"records":[]`) {
		t.Errorf("%d %s", code, body)
	}
}
