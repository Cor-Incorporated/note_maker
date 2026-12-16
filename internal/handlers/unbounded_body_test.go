package handlers

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gorilla/mux"
	briefdomain "github.com/teradakousuke/note_maker/internal/domain/brief"
	"github.com/teradakousuke/note_maker/internal/infrastructure/repository/memory"
)

func TestUnboundedBriefUpdateBody(t *testing.T) {
	previous := workflowStore
	t.Cleanup(func() { workflowStore = previous })
	workflowStore = memory.NewWorkflowStore()
	const sessionID = "session-bounded"
	if err := workflowStore.SaveBrief(sessionID, briefdomain.ArticleBrief{StyleProfileID: "profile-bounded", Theme: "keep"}); err != nil {
		t.Fatalf("save brief: %v", err)
	}

	small := updateBrief(t, sessionID, smallerJSONBody)
	large := updateBrief(t, sessionID, largerJSONBody)
	assertBoundedRead(t, small, smallerJSONBody, large, largerJSONBody)

	stored, ok := workflowStore.GetBrief(sessionID)
	if !ok {
		t.Fatal("brief missing after oversized update")
	}
	if stored.Theme != "keep" {
		t.Fatalf("oversized brief update changed stored theme to %d bytes", len(stored.Theme))
	}
}

func updateBrief(t *testing.T, sessionID string, offer int) int64 {
	t.Helper()
	body := &streamBody{offer: offer, prefix: `{"theme":"`, suffix: `"}`}
	request := httptest.NewRequest(http.MethodPatch, "/api/briefs/"+sessionID, body)
	request = mux.SetURLVars(request, map[string]string{"id": sessionID})
	request.ContentLength = int64(offer)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	UpdateBriefArtifactHandler(response, request)
	if response.Code >= 200 && response.Code < 300 {
		t.Fatalf("brief update accepted an oversized body with status %d after reading %d bytes", response.Code, body.read)
	}
	return int64(body.read)
}

func TestUnboundedAuthorStyleUpstream(t *testing.T) {
	previous := workflowStore
	t.Cleanup(func() { workflowStore = previous })
	workflowStore = memory.NewWorkflowStore()

	t.Run("rss", func(t *testing.T) {
		small := analyzeUpstream(t, "rss", smallerJSONBody, rssPrefix, "")
		large := analyzeUpstream(t, "rss", largerJSONBody, rssPrefix, "")
		assertBoundedRead(t, small, smallerJSONBody, large, largerJSONBody)
	})
	t.Run("html", func(t *testing.T) {
		small := analyzeUpstream(t, "html", smallerJSONBody, htmlPrefix, "")
		large := analyzeUpstream(t, "html", largerJSONBody, htmlPrefix, "")
		assertBoundedRead(t, small, smallerJSONBody, large, largerJSONBody)
	})
}

func TestSmallAuthorStyleFeedStillAnalyzes(t *testing.T) {
	previous := workflowStore
	t.Cleanup(func() { workflowStore = previous })
	workflowStore = memory.NewWorkflowStore()

	feed := `<?xml version="1.0"?><rss version="2.0"><channel><item><title>Hello</title><link>https://example.com/post</link><description><![CDATA[<p>Enough article content for a profile.</p>]]></description></item></channel></rss>`
	var reads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(int64(len(feed)))
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, feed)
	}))
	t.Cleanup(upstream.Close)

	status := postAnalyze(t, fmt.Sprintf("rss:%s/feed.xml", upstream.URL))
	if status != http.StatusOK {
		t.Fatalf("small feed status = %d, want success", status)
	}
	if reads.Load() != int64(len(feed)) {
		t.Fatalf("small feed delivered %d bytes, want %d", reads.Load(), len(feed))
	}
}

func analyzeUpstream(t *testing.T, selectorKind string, offer int, prefix, suffix string) int64 {
	t.Helper()
	var reads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		writeOffer(w, &reads, offer, prefix, suffix)
	}))
	t.Cleanup(upstream.Close)
	selector := fmt.Sprintf("%s:%s/document", selectorKind, upstream.URL)
	postAnalyze(t, selector)
	return reads.Load()
}

func postAnalyze(t *testing.T, selector string) int {
	t.Helper()
	payload := fmt.Sprintf(`{"persona_id":"terisuke","output_format_id":"note_article","source_selector":%q,"limit":1}`, selector)
	request := httptest.NewRequest(http.MethodPost, "/api/author-style/analyze", streamFromString(payload))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	AnalyzeAuthorStyleHandler(response, request)
	return response.Code
}

const (
	smallerJSONBody = 8 << 20
	largerJSONBody  = 24 << 20
	readSlack       = 512 << 10
	rssPrefix       = `<?xml version="1.0"?><rss version="2.0"><channel><item><title>t</title><description>`
	htmlPrefix      = `<!doctype html><html><body>`
)

type streamBody struct {
	offer  int
	prefix string
	suffix string
	read   int
}

func (b *streamBody) Read(p []byte) (int, error) {
	if b.read >= b.offer {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && b.read < b.offer {
		p[n] = b.at(b.read)
		n++
		b.read++
	}
	return n, nil
}

func (b *streamBody) at(index int) byte {
	if index < len(b.prefix) {
		return b.prefix[index]
	}
	if index >= b.offer-len(b.suffix) {
		return b.suffix[index-(b.offer-len(b.suffix))]
	}
	return 'a'
}

func streamFromString(value string) io.Reader {
	return &streamBody{offer: len(value), prefix: value}
}

func writeOffer(w http.ResponseWriter, reads *atomic.Int64, offer int, prefix, suffix string) {
	buf := make([]byte, 32<<10)
	for i := range buf {
		buf[i] = 'a'
	}
	written := 0
	flush := func(p []byte) bool {
		n, err := w.Write(p)
		reads.Add(int64(n))
		written += n
		return err == nil
	}
	if !flush([]byte(prefix)) {
		return
	}
	endOfPadding := offer - len(suffix)
	for written < endOfPadding {
		chunk := buf
		if remain := endOfPadding - written; remain < len(chunk) {
			chunk = chunk[:remain]
		}
		if !flush(chunk) {
			return
		}
	}
	_ = flush([]byte(suffix))
}

func assertBoundedRead(t *testing.T, smallRead int64, smallOffer int, largeRead int64, largeOffer int) {
	t.Helper()
	if smallRead >= int64(smallOffer)-readSlack {
		t.Fatalf("read %d of %d bytes from the smaller attacker body", smallRead, smallOffer)
	}
	if largeRead >= int64(largeOffer)-readSlack {
		t.Fatalf("read %d of %d bytes from the larger attacker body", largeRead, largeOffer)
	}
	diff := largeRead - smallRead
	if diff < 0 {
		diff = -diff
	}
	if diff > readSlack {
		t.Fatalf("bytes read grew with the attacker body: %d then %d", smallRead, largeRead)
	}
}
