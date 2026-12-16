package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	outputformat "github.com/teradakousuke/note_maker/internal/domain/format"
	personadomain "github.com/teradakousuke/note_maker/internal/domain/persona"
	"github.com/teradakousuke/note_maker/internal/infrastructure/repository/memory"
)

// sourcelessPersonaID has no built-in source, so analyze uses article_urls
// instead of a persona default that would fetch a public author feed.
const sourcelessPersonaID = "ssrf_caller"

// These tests describe the security property for caller-supplied source URLs:
// style analysis and article generation must not open a connection to loopback,
// link-local, or private addresses, including when a name resolves there or an
// otherwise reachable page redirects there. They fail while the import fetchers
// still perform that request.

func TestSourceImportDoesNotFetchDisallowedAddresses(t *testing.T) {
	title := "loopback-title-marker"
	body := "loopback-body-marker " + strings.Repeat("readable article sentence. ", 8)

	t.Run("analyze article url html", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze html selector", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"source_selector": "html:" + target.url, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze username html selector", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"username": "html:" + target.url, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze other loopback literal", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.2", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze ipv6 loopback", func(t *testing.T) {
		target := serveHTML(t, "::1", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze localhost name", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{rewriteHost(target.url, "localhost")}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze ipv6 localhost name", func(t *testing.T) {
		target := serveHTML(t, "::1", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{rewriteHost(target.url, "ip6-localhost")}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze private address", func(t *testing.T) {
		host := privateIPv4(t)
		target := serveHTML(t, host, "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze link-local metadata address", func(t *testing.T) {
		requireLocalAddress(t, "169.254.169.254/32")
		target := serveHTML(t, "169.254.169.254", "/article", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze rss url", func(t *testing.T) {
		target := serveRSS(t, "127.0.0.1", title, body)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze rss selector", func(t *testing.T) {
		target := serveRSS(t, "127.0.0.1", title, body)
		rec := postAnalyze(t, map[string]any{"source_selector": "rss:" + target.url, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("analyze non-html body is not requested", func(t *testing.T) {
		marker := "loopback-nonhtml-marker"
		target := serveBytes(t, "127.0.0.1", "/article", "text/plain", []byte(marker))
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits, marker)
	})

	t.Run("analyze https loopback is not dialed", func(t *testing.T) {
		target := serveAcceptOnly(t, "127.0.0.1")
		rec := postAnalyze(t, map[string]any{"article_urls": []string{target.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, target.hits)
	})

	t.Run("analyze redirect from loopback", func(t *testing.T) {
		secret := serveHTML(t, "127.0.0.1", "/secret", title, body)
		redirect := serveRedirect(t, "127.0.0.1", secret.url)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{redirect.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, secret.hits, title, body)
		assertDisallowedTargetUntouched(t, rec, redirect.hits, title, body)
	})

	t.Run("analyze redirect from non-private address to loopback", func(t *testing.T) {
		// 203.0.113.10 is documentation space, not loopback, link-local, or private.
		// A check of only the first URL must not be enough: the redirect target is fetched too.
		requireLocalAddress(t, "203.0.113.10/32")
		secret := serveHTML(t, "127.0.0.1", "/secret", title, body)
		redirect := serveRedirect(t, "203.0.113.10", secret.url)
		rec := postAnalyze(t, map[string]any{"article_urls": []string{redirect.url}, "limit": 1})
		assertDisallowedTargetUntouched(t, rec, secret.hits, title, body)
	})
}

func TestArticleGenerationDoesNotFetchDisallowedAddresses(t *testing.T) {
	title := "generate-title-marker"
	body := "generate-body-marker " + strings.Repeat("readable article sentence. ", 8)
	useImmediateGenerator(t)

	t.Run("note url html", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postGenerate(t, map[string]any{"note_url": target.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("username html selector", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postGenerate(t, map[string]any{"username": "html:" + target.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("username rss selector", func(t *testing.T) {
		target := serveRSS(t, "127.0.0.1", title, body)
		rec := postGenerate(t, map[string]any{"username": "rss:" + target.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("note url private address", func(t *testing.T) {
		host := privateIPv4(t)
		target := serveHTML(t, host, "/article", title, body)
		rec := postGenerate(t, map[string]any{"note_url": target.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("note url link-local", func(t *testing.T) {
		requireLocalAddress(t, "169.254.169.254/32")
		target := serveHTML(t, "169.254.169.254", "/article", title, body)
		rec := postGenerate(t, map[string]any{"note_url": target.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("note url localhost name", func(t *testing.T) {
		target := serveHTML(t, "127.0.0.1", "/article", title, body)
		rec := postGenerate(t, map[string]any{"note_url": rewriteHost(target.url, "localhost"), "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, title, body)
	})

	t.Run("note url redirect to loopback", func(t *testing.T) {
		requireLocalAddress(t, "203.0.113.10/32")
		secret := serveHTML(t, "127.0.0.1", "/secret", title, body)
		redirect := serveRedirect(t, "203.0.113.10", secret.url)
		rec := postGenerate(t, map[string]any{"note_url": redirect.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, secret.hits, title, body)
	})

	t.Run("non-html body is not requested", func(t *testing.T) {
		marker := "generate-nonhtml-marker"
		target := serveBytes(t, "127.0.0.1", "/article", "text/plain", []byte(marker))
		rec := postGenerate(t, map[string]any{"note_url": target.url, "theme": "theme"})
		assertDisallowedTargetUntouched(t, rec, target.hits, marker)
	})
}

type probe struct {
	url  string
	hits *atomic.Int32
}

func serveHTML(t *testing.T, host, path, title, body string) probe {
	t.Helper()
	page := "<html><head><title>" + title + "</title></head><body><article><h1>" + title +
		"</h1><p>" + body + "</p></article></body></html>"
	return serveBytes(t, host, path, "text/html; charset=utf-8", []byte(page))
}

func serveRSS(t *testing.T, host, title, body string) probe {
	t.Helper()
	feed := `<?xml version="1.0"?><rss version="2.0"><channel><item><title>` + title +
		`</title><link>https://example.com/post</link><description><![CDATA[<p>` + body +
		`</p>]]></description></item></channel></rss>`
	return serveBytes(t, host, "/feed.xml", "application/rss+xml", []byte(feed))
}

func serveRedirect(t *testing.T, host, target string) probe {
	t.Helper()
	started := serve(t, host, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}))
	started.url += "/redirect"
	return started
}

func serveBytes(t *testing.T, host, path, contentType string, payload []byte) probe {
	t.Helper()
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	started := serve(t, host, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(payload)
	}))
	started.url += path
	return started
}

func serve(t *testing.T, host string, handler http.Handler) probe {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen on %s: %v", host, err)
	}
	hits := &atomic.Int32{}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler.ServeHTTP(w, r)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return probe{url: "http://" + ln.Addr().String(), hits: hits}
}

func serveAcceptOnly(t *testing.T, host string) probe {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen on %s: %v", host, err)
	}
	hits := &atomic.Int32{}
	done := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				close(done)
				return
			}
			hits.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return probe{url: "https://" + ln.Addr().String() + "/article", hits: hits}
}

func rewriteHost(rawURL, host string) string {
	slash := strings.Index(rawURL, "://")
	if slash < 0 {
		return rawURL
	}
	rest := rawURL[slash+3:]
	path := "/"
	if i := strings.Index(rest, "/"); i >= 0 {
		path = rest[i:]
		rest = rest[:i]
	}
	_, port, err := net.SplitHostPort(rest)
	if err != nil {
		return rawURL
	}
	return "http://" + net.JoinHostPort(host, port) + path
}

func postAnalyze(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	workflowStore = memory.NewWorkflowStore()
	if err := workflowStore.SavePersona(personadomain.Persona{
		ID:            sourcelessPersonaID,
		DisplayName:   "Caller",
		Description:   "Caller with no default source",
		DefaultFormat: outputformat.IDNoteArticle,
		VoiceNotes:    personadomain.VoiceNotes{Tone: "plain"},
	}); err != nil {
		t.Fatalf("save persona: %v", err)
	}
	if _, ok := payload["persona_id"]; !ok {
		payload["persona_id"] = sourcelessPersonaID
	}
	return postJSON(t, AnalyzeAuthorStyleHandler, "/api/author-style/analyze", payload)
}

func postGenerate(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return postJSON(t, GenerateArticleHandler, "/api/generate", payload)
}

func postJSON(t *testing.T, handler http.HandlerFunc, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encoded))
	response := httptest.NewRecorder()
	handler(response, request)
	return response
}

func assertDisallowedTargetUntouched(t *testing.T, response *httptest.ResponseRecorder, hits *atomic.Int32, markers ...string) {
	t.Helper()
	if hits.Load() != 0 {
		t.Fatalf("disallowed target received %d request(s); status=%d body=%s", hits.Load(), response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, marker := range markers {
		if marker != "" && strings.Contains(body, marker) {
			t.Fatalf("response exposed fetched internal content %q: %s", marker, body)
		}
	}
	stored, err := workflowStore.ListAuthorStyles()
	if err != nil {
		t.Fatalf("list stored styles: %v", err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("encode stored styles: %v", err)
	}
	for _, marker := range markers {
		if marker != "" && strings.Contains(string(encoded), marker) {
			t.Fatalf("stored style exposed fetched internal content %q", marker)
		}
	}
}

func useImmediateGenerator(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"# Draft\n\nLocal draft."}}]}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("LLM_BASE_URL", server.URL+"/v1")
	t.Setenv("LLM_TIMEOUT_SECONDS", "5")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("all_proxy", "")
}

func privateIPv4(t *testing.T) string {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("list interfaces: %v", err)
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || !ip.IsPrivate() || ip.IsLoopback() {
				continue
			}
			return ip.String()
		}
	}
	t.Fatal("no private IPv4 address is assigned")
	return ""
}

func requireLocalAddress(t *testing.T, cidr string) {
	t.Helper()
	ip, _, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatalf("parse %s: %v", cidr, err)
	}
	host := ip.String()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err == nil {
		_ = ln.Close()
		return
	}
	if addErr := runIP("addr", "add", cidr, "dev", "lo"); addErr != nil {
		t.Fatalf("cannot bind %s and could not add it locally: listen %v; add %v", host, err, addErr)
	}
	t.Cleanup(func() { _ = runIP("addr", "del", cidr, "dev", "lo") })
	ln, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen on %s after adding it: %v", host, err)
	}
	_ = ln.Close()
}

func runIP(args ...string) error {
	if err := exec.Command("ip", args...).Run(); err == nil {
		return nil
	}
	return exec.Command("sudo", append([]string{"-n", "ip"}, args...)...).Run()
}
