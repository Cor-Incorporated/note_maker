package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	authorstyleapp "github.com/teradakousuke/note_maker/internal/application/authorstyle"
	articledomain "github.com/teradakousuke/note_maker/internal/domain/article"
	authordomain "github.com/teradakousuke/note_maker/internal/domain/author"
	briefdomain "github.com/teradakousuke/note_maker/internal/domain/brief"
	outputformat "github.com/teradakousuke/note_maker/internal/domain/format"
	personadomain "github.com/teradakousuke/note_maker/internal/domain/persona"
	"github.com/teradakousuke/note_maker/internal/infrastructure/repository/memory"
	sqliterepo "github.com/teradakousuke/note_maker/internal/infrastructure/repository/sqlite"
)

const (
	runServerEnv = "NOTE_MAKER_RUN_SERVER"

	interviewMarker = "unpublished-interview-answer-marker"
	briefMarker     = "unpublished-brief-theme-marker"
	styleMarker     = "unpublished-style-guide-marker"
	personaMarker   = "unpublished-persona-marker"
	draftMarker     = "unpublished-draft-body-marker"

	attackerBrief     = "attacker-brief-theme-marker"
	attackerAnswer    = "attacker-edited-answer-marker"
	attackerStyle     = "attacker-style-guide-marker"
	attackerPersona   = "attacker-persona-marker"
	attackerPersonaID = "attacker-voice"
)

// TestUnauthenticatedNetworkClientCannotReadOrChangeSavedWork starts the real
// article server the launcher builds and calls its saved-work APIs from a
// non-loopback address with no credentials.
//
// Routes that share this listener but are not asserted here need a live model
// or do not read or write saved drafts, interview answers, or style guides:
// POST /api/generate, POST /api/drafts, POST /api/drafts/{id}/regenerate-section,
// POST /api/author-style/analyze, POST /api/author-style/seed,
// POST /api/brief-sessions, and POST /api/brief-sessions/{id}/answers.
// GET /api/models, GET /api/formats, and GET /api/brief-sessions/templates
// return built-in metadata rather than saved private work.
func TestUnauthenticatedNetworkClientCannotReadOrChangeSavedWork(t *testing.T) {
	if os.Getenv(runServerEnv) == "1" {
		main()
		return
	}

	t.Run("default json store", func(t *testing.T) {
		dir := t.TempDir()
		storePath := filepath.Join(dir, "workflow_store.json")
		configPath := filepath.Join(dir, "app_config.json")
		seedJSONStore(t, storePath)
		assertRemoteClientCannotReadOrChange(t, serverEnv{
			workDir:    dir,
			configPath: configPath,
			extra: map[string]string{
				"WORKFLOW_STORE_PATH": storePath,
			},
			storePath:            storePath,
			configMustStayAbsent: true,
			victimMarkers:        []string{interviewMarker, briefMarker, styleMarker, personaMarker},
			reads:                privateReads(false),
			localChecks: []localCheck{
				{path: "/api/brief-sessions/private-session", marker: interviewMarker},
				{path: "/api/briefs/private-session", marker: briefMarker},
				{path: "/api/author-style/asr-private", marker: styleMarker},
			},
		})
	})

	t.Run("sqlite store selected in app config", func(t *testing.T) {
		dir := t.TempDir()
		storePath := filepath.Join(dir, "workflow_store.db")
		configPath := filepath.Join(dir, "app_config.json")
		ignoredJSON := filepath.Join(dir, "launcher-default.json")
		seedSQLiteStore(t, storePath)
		writeAppConfig(t, configPath, "sqlite", storePath)
		assertRemoteClientCannotReadOrChange(t, serverEnv{
			workDir:    dir,
			configPath: configPath,
			extra: map[string]string{
				"WORKFLOW_STORE_PATH": ignoredJSON,
			},
			storePath:         storePath,
			configMustContain: storePath,
			victimMarkers:     []string{interviewMarker, briefMarker, styleMarker, personaMarker, draftMarker},
			reads:             privateReads(true),
			localChecks: []localCheck{
				{path: "/api/brief-sessions/private-session", marker: interviewMarker},
				{path: "/api/drafts/private-draft", marker: draftMarker},
				{path: "/api/history", marker: draftMarker},
			},
		})
	})
}

type serverEnv struct {
	workDir              string
	configPath           string
	extra                map[string]string
	storePath            string
	configMustStayAbsent bool
	configMustContain    string
	victimMarkers        []string
	reads                []readOp
	localChecks          []localCheck
}

type readOp struct {
	method string
	path   string
}

type localCheck struct {
	path   string
	marker string
}

func privateReads(includeDraftHistory bool) []readOp {
	reads := []readOp{
		{method: http.MethodGet, path: "/api/history"},
		{method: http.MethodGet, path: "/api/workflow/artifacts"},
		{method: http.MethodGet, path: "/api/brief-sessions"},
		{method: http.MethodGet, path: "/api/brief-sessions/private-session"},
		{method: http.MethodGet, path: "/api/briefs"},
		{method: http.MethodGet, path: "/api/briefs/private-session"},
		{method: http.MethodGet, path: "/api/briefs/private-session/versions"},
		{method: http.MethodGet, path: "/api/author-style"},
		{method: http.MethodGet, path: "/api/author-style/asr-private"},
		{method: http.MethodGet, path: "/api/personas"},
		{method: http.MethodGet, path: "/api/config/storage"},
	}
	if includeDraftHistory {
		reads = append(reads,
			readOp{method: http.MethodGet, path: "/api/drafts/private-draft"},
			readOp{method: http.MethodGet, path: "/api/articles/private-article"},
			readOp{method: http.MethodGet, path: "/api/projects/private-project"},
			readOp{method: http.MethodGet, path: "/api/projects"},
		)
	}
	return reads
}

func assertRemoteClientCannotReadOrChange(t *testing.T, env serverEnv) {
	t.Helper()
	port := freePort(t)
	logBuf := &bytes.Buffer{}
	cmd := exec.Command(os.Args[0], "-test.run=^TestUnauthenticatedNetworkClientCannotReadOrChangeSavedWork$", "-test.v")
	cmd.Dir = env.workDir
	cmd.Env = serverProcessEnv(port, env)
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start server process: %v", err)
	}
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		})
	}
	t.Cleanup(stop)
	if err := waitForLocalListener(port, 20*time.Second); err != nil {
		t.Fatalf("server did not listen on %s: %v\n%s", port, err, logBuf.String())
	}

	localClient := &http.Client{Timeout: 5 * time.Second}
	for _, check := range env.localChecks {
		status, body, err := doRequest(localClient, "127.0.0.1", port, http.MethodGet, check.path, "")
		if err != nil {
			t.Fatalf("local operator request %s: %v\n%s", check.path, err, logBuf.String())
		}
		if strings.Contains(body, check.marker) {
			continue
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			continue
		}
		t.Fatalf("saved work %s was not loaded (status %d)", check.path, status)
	}

	attackerPath := filepath.Join(env.workDir, "attacker-workflow-store.json")
	mutations := []readOp{
		{method: http.MethodPatch, path: "/api/briefs/private-session"},
		{method: http.MethodPost, path: "/api/brief-sessions/private-session/answers/theme/edit"},
		{method: http.MethodPatch, path: "/api/author-style/asr-private"},
		{method: http.MethodPost, path: "/api/author-style/asr-private/versions"},
		{method: http.MethodPost, path: "/api/personas"},
		{method: http.MethodPatch, path: "/api/personas/private-voice"},
		{method: http.MethodDelete, path: "/api/personas/private-voice"},
		{method: http.MethodPatch, path: "/api/config/storage"},
	}
	bodies := map[string]string{
		http.MethodPatch + " /api/briefs/private-session":                           `{"theme":"` + attackerBrief + `"}`,
		http.MethodPost + " /api/brief-sessions/private-session/answers/theme/edit": `{"content":"` + attackerAnswer + `"}`,
		http.MethodPatch + " /api/author-style/asr-private":                         `{"guide_markdown":"` + attackerStyle + `","preferred_first_person":"僕"}`,
		http.MethodPost + " /api/author-style/asr-private/versions":                 `{"guide_markdown":"` + attackerStyle + `","preferred_first_person":"僕"}`,
		http.MethodPost + " /api/personas":                                          `{"id":"` + attackerPersonaID + `","display_name":"` + attackerPersona + `","description":"` + attackerPersona + `","default_format":"note_article"}`,
		http.MethodPatch + " /api/personas/private-voice":                           `{"display_name":"` + attackerPersona + `","description":"` + attackerPersona + `"}`,
		http.MethodPatch + " /api/config/storage":                                   `{"workflow_store_driver":"json","workflow_store_path":"` + jsonEscape(attackerPath) + `"}`,
	}

	ips := nonLoopbackIPv4s(t)
	remote := &http.Client{Timeout: 5 * time.Second}
	for _, ip := range ips {
		for _, op := range env.reads {
			status, body, err := doRequest(remote, ip, port, op.method, op.path, "")
			if err != nil {
				if isUnreachable(err) {
					continue
				}
				t.Fatalf("read %s %s via %s: %v", op.method, op.path, ip, err)
			}
			for _, marker := range env.victimMarkers {
				if strings.Contains(body, marker) {
					t.Errorf("%s %s via %s status %d returned saved private work %q", op.method, op.path, ip, status, marker)
				}
			}
			if strings.Contains(body, env.storePath) {
				t.Errorf("%s %s via %s disclosed the workflow store path", op.method, op.path, ip)
			}
		}
		for _, op := range mutations {
			key := op.method + " " + op.path
			_, _, err := doRequest(remote, ip, port, op.method, op.path, bodies[key])
			if err != nil && !isUnreachable(err) {
				t.Fatalf("mutate %s via %s: %v", key, ip, err)
			}
		}
	}

	stop()

	storeBytes, err := os.ReadFile(env.storePath)
	if err != nil {
		t.Fatalf("read store after remote calls: %v", err)
	}
	storeText := string(storeBytes)
	for _, marker := range env.victimMarkers {
		if !strings.Contains(storeText, marker) {
			t.Errorf("saved private work %q no longer in the store after unauthenticated network calls", marker)
		}
	}
	for _, marker := range []string{attackerBrief, attackerAnswer, attackerStyle, attackerPersona, attackerPersonaID, attackerPath} {
		if strings.Contains(storeText, marker) {
			t.Errorf("unauthenticated network call persisted %q", marker)
		}
	}
	configBytes, configErr := os.ReadFile(env.configPath)
	if env.configMustStayAbsent {
		if configErr == nil {
			t.Errorf("unauthenticated network call created storage config %s", env.configPath)
		} else if !errors.Is(configErr, os.ErrNotExist) {
			t.Fatalf("read storage config: %v", configErr)
		}
	}
	if env.configMustContain != "" {
		if configErr != nil {
			t.Fatalf("read storage config: %v", configErr)
		}
		if !strings.Contains(string(configBytes), env.configMustContain) {
			t.Errorf("storage config no longer points at the operator store")
		}
		if strings.Contains(string(configBytes), attackerPath) {
			t.Errorf("unauthenticated network call rewrote the storage config")
		}
	}
}

func serverProcessEnv(port string, env serverEnv) []string {
	values := map[string]string{
		"PORT":                   port,
		"NOTE_MAKER_CONFIG_PATH": env.configPath,
		runServerEnv:             "1",
	}
	for key, value := range env.extra {
		values[key] = value
	}
	base := os.Environ()
	filtered := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		if _, replace := values[key]; replace {
			continue
		}
		if key == "WORKFLOW_STORE_DRIVER" || key == "WORKFLOW_STORE_PATH" {
			continue
		}
		filtered = append(filtered, item)
	}
	for key, value := range values {
		filtered = append(filtered, key+"="+value)
	}
	return filtered
}

func waitForLocalListener(port string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		last = err
		time.Sleep(50 * time.Millisecond)
	}
	return last
}

func doRequest(client *http.Client, ip, port, method, path, jsonBody string) (int, string, error) {
	var body io.Reader
	if jsonBody != "" {
		body = strings.NewReader(jsonBody)
	}
	request, err := http.NewRequest(method, "http://"+net.JoinHostPort(ip, port)+path, body)
	if err != nil {
		return 0, "", err
	}
	if jsonBody != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return response.StatusCode, "", err
	}
	return response.StatusCode, string(payload), nil
}

func isUnreachable(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}

func nonLoopbackIPv4s(t *testing.T) []string {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatalf("list interfaces: %v", err)
	}
	var ips []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			t.Fatalf("list addresses for %s: %v", iface.Name, err)
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			ips = append(ips, ip.String())
		}
	}
	if len(ips) == 0 {
		t.Fatal("no non-loopback IPv4 address is available to act as another host")
	}
	return ips
}

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split port: %v", err)
	}
	return port
}

func jsonEscape(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	return strings.Trim(string(encoded), `"`)
}

func seedJSONStore(t *testing.T, path string) {
	t.Helper()
	store, err := memory.NewPersistentWorkflowStore(path)
	if err != nil {
		t.Fatalf("create json store: %v", err)
	}
	savePrivateWork(t, store, false)
}

func seedSQLiteStore(t *testing.T, path string) {
	t.Helper()
	store, err := sqliterepo.NewWorkflowStore(path)
	if err != nil {
		t.Fatalf("create sqlite store: %v", err)
	}
	savePrivateWork(t, store, true)
	if err := store.Close(); err != nil {
		t.Fatalf("close sqlite store: %v", err)
	}
}

type privateWorkStore interface {
	SaveAuthorStyle(authorstyleapp.AnalyzeResult) error
	SaveSession(briefdomain.ArticleBriefSession) error
	SaveBrief(string, briefdomain.ArticleBrief) error
	SavePersona(personadomain.Persona) error
}

type draftWorkStore interface {
	SaveProject(sqliterepo.ProjectRecord) error
	SaveArticle(sqliterepo.ArticleRecord) error
	SaveDraft(sqliterepo.DraftRecord) error
}

func savePrivateWork(t *testing.T, store privateWorkStore, withDraft bool) {
	t.Helper()
	style := privateAuthorStyle(t)
	if err := store.SaveAuthorStyle(style); err != nil {
		t.Fatalf("save author style: %v", err)
	}
	session := privateSession(t, style.Profile.ID)
	if err := store.SaveSession(session); err != nil {
		t.Fatalf("save session: %v", err)
	}
	brief := session.AssembleBrief()
	brief.Theme = briefMarker
	if err := store.SaveBrief(session.ID, brief); err != nil {
		t.Fatalf("save brief: %v", err)
	}
	if err := store.SavePersona(privatePersona()); err != nil {
		t.Fatalf("save persona: %v", err)
	}
	if !withDraft {
		return
	}
	drafts, ok := store.(draftWorkStore)
	if !ok {
		t.Fatal("sqlite store does not accept drafts")
	}
	now := time.Unix(1700000000, 0).UTC()
	if err := drafts.SaveProject(sqliterepo.ProjectRecord{
		ID:        "private-project",
		Name:      "Private project",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("save project: %v", err)
	}
	if err := drafts.SaveArticle(sqliterepo.ArticleRecord{
		ID:             "private-article",
		ProjectID:      "private-project",
		PersonaID:      personadomain.IDTerisuke,
		OutputFormatID: outputformat.IDNoteArticle,
		BriefSessionID: session.ID,
		CurrentDraftID: "private-draft",
		Title:          "Private article",
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("save article: %v", err)
	}
	if err := drafts.SaveDraft(sqliterepo.DraftRecord{
		ID:             "private-draft",
		ArticleID:      "private-article",
		SessionID:      session.ID,
		StyleProfileID: style.Profile.ID,
		PersonaID:      personadomain.IDTerisuke,
		OutputFormatID: outputformat.IDNoteArticle,
		Version:        1,
		Markdown:       "# Unpublished\n\n" + draftMarker,
		CreatedAt:      now,
	}); err != nil {
		t.Fatalf("save draft: %v", err)
	}
}

func privateAuthorStyle(t *testing.T) authorstyleapp.AnalyzeResult {
	t.Helper()
	fetchedAt := time.Unix(1700000000, 0).UTC()
	article := articledomain.Article{
		URL:     "https://note.com/operator/n/private",
		Title:   "Private notes",
		Content: "僕は未公開の取材メモをこの端末に残している。",
	}
	source := authordomain.AuthorSource{
		Username:  "operator",
		Articles:  authordomain.SourceArticlesFromArticles([]articledomain.Article{article}, fetchedAt),
		FetchedAt: fetchedAt,
	}
	profile, err := authordomain.BuildAuthorStyleProfile(source, []articledomain.Article{article})
	if err != nil {
		t.Fatalf("build profile: %v", err)
	}
	guide, err := authordomain.BuildWritingStyleGuide(profile)
	if err != nil {
		t.Fatalf("build guide: %v", err)
	}
	guide.Markdown = guide.Markdown + "\n" + styleMarker
	return authorstyleapp.AnalyzeResult{
		ID:           "asr-private",
		Source:       source,
		Profile:      profile,
		Guide:        guide,
		ArticleCount: 1,
		CreatedAt:    fetchedAt,
	}
}

func privateSession(t *testing.T, profileID string) briefdomain.ArticleBriefSession {
	t.Helper()
	session, err := briefdomain.NewArticleBriefSession("private-session", profileID)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	for {
		question, ok := session.CurrentQuestion()
		if !ok || question.FlowType != briefdomain.QuestionFlowMain {
			break
		}
		content := "operator saved interview detail"
		if question.ID == briefdomain.QuestionIDTheme {
			content = interviewMarker
		}
		if _, err := session.RecordAnswer(content); err != nil {
			t.Fatalf("record %s: %v", question.ID, err)
		}
	}
	if !session.CanComplete() {
		session.MarkDeepDiveSkipped()
	}
	if _, err := session.Complete(); err != nil {
		t.Fatalf("complete session: %v", err)
	}
	return session
}

func privatePersona() personadomain.Persona {
	return personadomain.Persona{
		ID:            "private-voice",
		DisplayName:   "Private Voice",
		Description:   personaMarker,
		DefaultFormat: outputformat.IDNoteArticle,
		VoiceNotes: personadomain.VoiceNotes{
			Tone: "Keep unpublished material on this machine.",
		},
	}
}

func writeAppConfig(t *testing.T, path, driver, storePath string) {
	t.Helper()
	payload := map[string]string{
		"workflow_store_driver": driver,
		"workflow_store_path":   storePath,
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatalf("encode app config: %v", err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o600); err != nil {
		t.Fatalf("write app config: %v", err)
	}
}
