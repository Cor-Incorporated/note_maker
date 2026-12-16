package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sourcedomain "github.com/teradakousuke/note_maker/internal/domain/source"
)

func TestUnboundedGitHubNoteQiitaAndZennBodies(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, client *http.Client, base string)
	}{
		{
			name: "github contents",
			run: func(t *testing.T, client *http.Client, base string) {
				fetcher := NewGitHubMarkdownFetcher(client)
				_, _ = fetcher.FetchList(context.Background(), sourcedomain.Ref{
					Kind: sourcedomain.KindGitHub,
					Ref:  "owner/repo/docs",
				}, 1)
			},
		},
		{
			name: "github raw markdown",
			run: func(t *testing.T, client *http.Client, base string) {
				fetcher := NewGitHubMarkdownFetcher(client)
				_, _ = fetcher.FetchArticle(context.Background(), sourcedomain.Ref{
					Kind: sourcedomain.KindGitHub,
					URL:  "https://github.com/owner/repo/blob/main/huge.md",
				})
			},
		},
		{
			name: "note article",
			run: func(t *testing.T, client *http.Client, base string) {
				router := NewRouterWithClient(client)
				_, _ = router.FetchArticle(context.Background(), sourcedomain.Ref{
					Kind: sourcedomain.KindNote,
					URL:  "https://note.com/writer/n/nabc",
				})
			},
		},
		{
			name: "qiita article",
			run: func(t *testing.T, client *http.Client, base string) {
				router := NewRouterWithClient(client)
				_, _ = router.FetchArticle(context.Background(), sourcedomain.Ref{
					Kind: sourcedomain.KindQiita,
					URL:  "https://qiita.com/writer/items/item1",
				})
			},
		},
		{
			name: "zenn article",
			run: func(t *testing.T, client *http.Client, base string) {
				router := NewRouterWithClient(client)
				_, _ = router.FetchArticle(context.Background(), sourcedomain.Ref{
					Kind: sourcedomain.KindZenn,
					URL:  "https://zenn.dev/writer/articles/huge",
				})
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			small := fetchOffer(t, smallerUpstreamBody, tt.run)
			large := fetchOffer(t, largerUpstreamBody, tt.run)
			assertBoundedRead(t, small, smallerUpstreamBody, large, largerUpstreamBody)
		})
	}
}

func TestUnboundedNoteFeedAndCompatibilityAPI(t *testing.T) {
	t.Run("rss", func(t *testing.T) {
		small := noteUserOffer(t, smallerUpstreamBody, func(path string) bool {
			return strings.HasSuffix(path, "/rss")
		}, "<rss><channel><item><title>t</title><description>", "")
		large := noteUserOffer(t, largerUpstreamBody, func(path string) bool {
			return strings.HasSuffix(path, "/rss")
		}, "<rss><channel><item><title>t</title><description>", "")
		assertBoundedRead(t, small, smallerUpstreamBody, large, largerUpstreamBody)
	})
	t.Run("compatibility api", func(t *testing.T) {
		// The JSON value has to stay valid until the final bytes. A decoder
		// stops at the first syntax error and would hide an unbounded read.
		prefix := `{"data":{"contents":[{"status":"draft","name":"`
		suffix := `"}]}}`
		small := noteUserOffer(t, smallerUpstreamBody, func(path string) bool {
			return strings.Contains(path, "/api/")
		}, prefix, suffix)
		large := noteUserOffer(t, largerUpstreamBody, func(path string) bool {
			return strings.Contains(path, "/api/")
		}, prefix, suffix)
		assertBoundedRead(t, small, smallerUpstreamBody, large, largerUpstreamBody)
	})
	t.Run("article compatibility api", func(t *testing.T) {
		prefix := `{"data":{"name":"t","body":"`
		suffix := `"}}`
		small := noteArticleOffer(t, smallerUpstreamBody, prefix, suffix)
		large := noteArticleOffer(t, largerUpstreamBody, prefix, suffix)
		assertBoundedRead(t, small, smallerUpstreamBody, large, largerUpstreamBody)
	})
}

func noteArticleOffer(t *testing.T, offer int, prefix, suffix string) int64 {
	t.Helper()
	const emptyPage = `<!doctype html><html><body><p>no article</p></body></html>`
	var reads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/api/") {
			_, _ = w.Write([]byte(emptyPage))
			reads.Add(int64(len(emptyPage)))
			return
		}
		writeOffer(w, &reads, offer, prefix, suffix)
	}))
	t.Cleanup(upstream.Close)
	fetcher := NewRouterWithClient(mappedClient(upstream.URL)).note
	_, _ = fetcher.FetchArticle(context.Background(), "https://note.com/writer/n/nabc")
	return reads.Load()
}

func noteUserOffer(t *testing.T, offer int, huge func(path string) bool, prefix, suffix string) int64 {
	t.Helper()
	const shortPage = `<!doctype html><html><body><article><p>short</p></article></body></html>`
	var reads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !huge(r.URL.Path) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(shortPage))
			reads.Add(int64(len(shortPage)))
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		writeOffer(w, &reads, offer, prefix, suffix)
	}))
	t.Cleanup(upstream.Close)
	fetcher := NewRouterWithClient(mappedClient(upstream.URL)).note
	_, _ = fetcher.FetchUserLatestArticles(context.Background(), "writer", 1)
	return reads.Load()
}

func fetchOffer(t *testing.T, offer int, run func(t *testing.T, client *http.Client, base string)) int64 {
	t.Helper()
	var reads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		writeOffer(w, &reads, offer, upstreamPrefix(r.URL.Path), upstreamSuffix(r.URL.Path))
	}))
	t.Cleanup(upstream.Close)
	run(t, mappedClient(upstream.URL), upstream.URL)
	return reads.Load()
}

func upstreamPrefix(path string) string {
	switch {
	case strings.HasPrefix(path, "/api/v2/items"):
		return `{"id":"item1","url":"https://qiita.com/writer/items/item1","title":"t","body":"`
	case strings.Contains(path, "/articles/"):
		// bodyHtml lets Zenn return after one document read.
		return `<!doctype html><html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"article":{"title":"t","bodyHtml":"<p>x</p>"}}}}</script>`
	default:
		// HTML, XML, and Markdown readers all accept a leading document
		// fragment followed by attacker-controlled bytes.
		return "<article><p>x</p>"
	}
}

func upstreamSuffix(path string) string {
	switch {
	case strings.HasPrefix(path, "/api/v2/items"):
		return `","rendered_body":"<p>x</p>"}`
	case strings.Contains(path, "/articles/"):
		return `</body></html>`
	default:
		return "</article>"
	}
}

const (
	smallerUpstreamBody = 8 << 20
	largerUpstreamBody  = 24 << 20
	upstreamReadSlack   = 512 << 10
)

func writeOffer(w http.ResponseWriter, reads *atomic.Int64, offer int, prefix, suffix string) {
	if len(prefix)+len(suffix) >= offer {
		prefix = prefix[:0]
		suffix = suffix[:0]
	}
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
	if prefix != "" && !flush([]byte(prefix)) {
		return
	}
	endOfPadding := offer - len(suffix)
	for written < endOfPadding {
		chunk := buf
		if remain := endOfPadding - written; remain < len(chunk) {
			chunk = chunk[:remain]
		}
		if len(chunk) == 0 {
			break
		}
		if !flush(chunk) {
			return
		}
	}
	if suffix != "" {
		_ = flush([]byte(suffix))
	}
}

func assertBoundedRead(t *testing.T, smallRead int64, smallOffer int, largeRead int64, largeOffer int) {
	t.Helper()
	if smallRead >= int64(smallOffer)-upstreamReadSlack {
		t.Fatalf("read %d of %d bytes from the smaller attacker body", smallRead, smallOffer)
	}
	if largeRead >= int64(largeOffer)-upstreamReadSlack {
		t.Fatalf("read %d of %d bytes from the larger attacker body", largeRead, largeOffer)
	}
	diff := largeRead - smallRead
	if diff < 0 {
		diff = -diff
	}
	if diff > upstreamReadSlack {
		t.Fatalf("bytes read grew with the attacker body: %d then %d", smallRead, largeRead)
	}
}
