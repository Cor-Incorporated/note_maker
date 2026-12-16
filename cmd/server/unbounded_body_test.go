package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
)

// Smaller and larger attacker bodies are both far beyond a drafting API
// payload. A fix must stop reading at a fixed ceiling, so the two reads stay
// near each other and neither consumes its whole body.
const (
	smallerJSONBody = 8 << 20
	largerJSONBody  = 24 << 20
	readSlack       = 512 << 10
)

func TestUnboundedAPIJSONBody(t *testing.T) {
	router := mux.NewRouter()
	registerRoutes(router)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	cases := []struct {
		name   string
		method string
		path   string
		prefix string
		suffix string
	}{
		{
			name:   "seed",
			method: http.MethodPost,
			path:   "/api/author-style/seed",
			prefix: `{"persona_id":"`,
			suffix: `"}`,
		},
		{
			name:   "generate",
			method: http.MethodPost,
			path:   "/api/generate",
			prefix: `{"theme":"`,
			suffix: `"}`,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			small := postStreamedJSON(t, server.URL+tt.path, tt.method, tt.prefix, tt.suffix, smallerJSONBody)
			large := postStreamedJSON(t, server.URL+tt.path, tt.method, tt.prefix, tt.suffix, largerJSONBody)
			assertBoundedRead(t, small, smallerJSONBody, large, largerJSONBody)
		})
	}
}

func postStreamedJSON(t *testing.T, rawURL, method, prefix, suffix string, offer int) int64 {
	t.Helper()
	body := &streamBody{offer: offer, prefix: prefix, suffix: suffix}
	request, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.ContentLength = int64(offer)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		// A refused oversized request may reset the connection. The bytes
		// already pulled from the attacker stream are what matters.
		return int64(body.read)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		t.Fatalf("%s %s accepted an oversized body with status %d after reading %d bytes", method, rawURL, response.StatusCode, body.read)
	}
	return int64(body.read)
}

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
