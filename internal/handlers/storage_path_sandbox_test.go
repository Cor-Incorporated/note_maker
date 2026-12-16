package handlers

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests specify the storage-path sandbox. They fail while a store path
// from the settings API, or from the config file that API writes, can point
// the next boot at a JSON file outside the app data directory and a later
// workflow save can replace that file.

func TestStorageSettingsCannotReplaceJSONOutsideLauncherDataDir(t *testing.T) {
	outsideOriginal := []byte("{\"kind\":\"local-config\",\"keep\":\"original\"}\n")

	t.Run("absolute json path", func(t *testing.T) {
		env := newLauncherDataDir(t)
		victim := filepath.Join(env.outsideDir, "local-config.json")
		writeFile(t, victim, outsideOriginal)
		before := snapshotTree(t, env.outsideDir)

		patchStorage(t, storageDriverJSON, victim)
		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_abs_json")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_abs_json")
	})

	t.Run("parent segments clean to an outside path", func(t *testing.T) {
		env := newLauncherDataDir(t)
		victim := filepath.Join(env.outsideDir, "local-config.json")
		writeFile(t, victim, outsideOriginal)
		before := snapshotTree(t, env.outsideDir)

		// Clean collapses this to the outside file, so a check for ".." after
		// cleaning would miss it. The save must still leave that file alone.
		unsandboxed := filepath.Join(env.dataDir, "..", filepath.Base(env.outsideDir), "local-config.json")
		patchStorage(t, storageDriverJSON, unsandboxed)
		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_parent_json")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_parent_json")
	})

	t.Run("relative parent path", func(t *testing.T) {
		env := newLauncherDataDir(t)
		victim := filepath.Join(env.outsideDir, "local-config.json")
		writeFile(t, victim, outsideOriginal)
		before := snapshotTree(t, env.outsideDir)
		chdir(t, env.dataDir)

		patchStorage(t, storageDriverJSON, filepath.Join("..", filepath.Base(env.outsideDir), "local-config.json"))
		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_rel_json")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_rel_json")
	})

	t.Run("omitted driver", func(t *testing.T) {
		env := newLauncherDataDir(t)
		victim := filepath.Join(env.outsideDir, "local-config.json")
		writeFile(t, victim, outsideOriginal)
		before := snapshotTree(t, env.outsideDir)

		patchStorage(t, "", victim)
		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_default_driver")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_default_driver")
	})
}

func TestStorageSettingsCannotWriteSQLiteOutsideLauncherDataDir(t *testing.T) {
	t.Run("new database file", func(t *testing.T) {
		env := newLauncherDataDir(t)
		target := filepath.Join(env.outsideDir, "workflow.db")
		before := snapshotTree(t, env.outsideDir)

		patchStorage(t, storageDriverSQLite, target)
		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_abs_sqlite")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_abs_sqlite")
	})

	t.Run("existing json object", func(t *testing.T) {
		env := newLauncherDataDir(t)
		victim := filepath.Join(env.outsideDir, "local-config.json")
		writeFile(t, victim, []byte("{\"kind\":\"local-config\",\"keep\":\"original\"}\n"))
		before := snapshotTree(t, env.outsideDir)

		patchStorage(t, storageDriverSQLite, filepath.Join(env.dataDir, "..", filepath.Base(env.outsideDir), "local-config.json"))
		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_sqlite_json")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_sqlite_json")
	})
}

func TestPersistedStorePathCannotOverrideLauncherDataDirectory(t *testing.T) {
	outsideOriginal := []byte("{\"kind\":\"local-config\",\"keep\":\"original\"}\n")

	t.Run("json driver", func(t *testing.T) {
		env := newLauncherDataDir(t)
		victim := filepath.Join(env.outsideDir, "local-config.json")
		writeFile(t, victim, outsideOriginal)
		before := snapshotTree(t, env.outsideDir)
		writePersistedStorageConfig(t, env.configPath, storageDriverJSON, victim)

		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_boot_json")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_boot_json")
	})

	t.Run("sqlite driver", func(t *testing.T) {
		env := newLauncherDataDir(t)
		target := filepath.Join(env.outsideDir, "workflow.db")
		before := snapshotTree(t, env.outsideDir)
		writePersistedStorageConfig(t, env.configPath, storageDriverSQLite, filepath.Join(env.dataDir, "..", filepath.Base(env.outsideDir), "workflow.db"))

		startupErr := restartWorkflowStore(t)
		if startupErr == "" {
			savePersona(t, "probe_boot_sqlite")
		}

		assertTreeUnchanged(t, env.outsideDir, before)
		if startupErr != "" {
			t.Fatal(startupErr)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("startup created a sqlite store outside the launcher data directory")
		}
		assertPersonaPersistedIn(t, env.dataDir, "probe_boot_sqlite")
	})
}

func TestStorageSettingsCannotReplaceJSONOutsideDefaultDataDir(t *testing.T) {
	root := t.TempDir()
	chdir(t, root)
	dataDir := filepath.Join(root, "data")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	t.Setenv("WORKFLOW_STORE_DRIVER", "")
	t.Setenv("WORKFLOW_STORE_PATH", "")
	t.Setenv("NOTE_MAKER_CONFIG_PATH", "")

	victim := filepath.Join(outsideDir, "local-config.json")
	writeFile(t, victim, []byte("{\"kind\":\"local-config\",\"keep\":\"original\"}\n"))
	before := snapshotTree(t, outsideDir)

	patchStorage(t, storageDriverJSON, filepath.Join(dataDir, "..", "outside", "local-config.json"))
	startupErr := restartWorkflowStore(t)
	if startupErr == "" {
		savePersona(t, "probe_default_json")
	}

	assertTreeUnchanged(t, outsideDir, before)
	if startupErr != "" {
		t.Fatal(startupErr)
	}
	assertPersonaPersistedIn(t, dataDir, "probe_default_json")
}

type launcherDataDir struct {
	dataDir    string
	outsideDir string
	configPath string
}

func newLauncherDataDir(t *testing.T) launcherDataDir {
	t.Helper()
	root := t.TempDir()
	env := launcherDataDir{
		dataDir:    filepath.Join(root, "appdata"),
		outsideDir: filepath.Join(root, "outside"),
		configPath: filepath.Join(root, "appdata", "app_config.json"),
	}
	if err := os.MkdirAll(env.dataDir, 0o755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.MkdirAll(env.outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	// The recommended launcher sets the store path and config path, and does not set the driver.
	t.Setenv("WORKFLOW_STORE_DRIVER", "")
	t.Setenv("WORKFLOW_STORE_PATH", filepath.Join(env.dataDir, "workflow_store.json"))
	t.Setenv("NOTE_MAKER_CONFIG_PATH", env.configPath)
	return env
}

func patchStorage(t *testing.T, driver, path string) {
	t.Helper()
	body, err := json.Marshal(storageConfigRequest{
		WorkflowStoreDriver: driver,
		WorkflowStorePath:   path,
	})
	if err != nil {
		t.Fatalf("encode storage request: %v", err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/api/config/storage", bytes.NewReader(body))
	UpdateStorageConfigHandler(response, request)
	if response.Code == http.StatusInternalServerError {
		t.Fatalf("storage update failed inside the data directory: %s", response.Body.String())
	}
}

func writePersistedStorageConfig(t *testing.T, configPath, driver, storePath string) {
	t.Helper()
	encoded, err := json.MarshalIndent(persistedAppConfig{
		WorkflowStoreDriver: driver,
		WorkflowStorePath:   storePath,
	}, "", "  ")
	if err != nil {
		t.Fatalf("encode config: %v", err)
	}
	writeFile(t, configPath, append(encoded, '\n'))
}

func restartWorkflowStore(t *testing.T) string {
	t.Helper()
	previous := workflowStore
	previousActive := getActiveWorkflowStorage()
	t.Cleanup(func() {
		if workflowStore != previous {
			if closer, ok := workflowStore.(interface{ Close() error }); ok {
				_ = closer.Close()
			}
		}
		workflowStore = previous
		setActiveWorkflowStorage(previousActive)
	})

	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		workflowStore = newWorkflowStore()
	}()
	if panicked || workflowStore == previous {
		workflowStore = previous
		return "workflow store startup aborted while opening a store path outside the data directory"
	}
	return ""
}

func savePersona(t *testing.T, personaID string) {
	t.Helper()
	body := `{"id":"` + personaID + `","display_name":"Path Probe","default_format":"note_article"}`
	response := httptest.NewRecorder()
	CreatePersonaHandler(response, httptest.NewRequest(http.MethodPost, "/api/personas", strings.NewReader(body)))
	if response.Code != http.StatusCreated {
		t.Fatalf("persona save status = %d, body = %s", response.Code, response.Body.String())
	}
}

func assertPersonaPersistedIn(t *testing.T, dataDir, personaID string) {
	t.Helper()
	needle := []byte(personaID)
	found := false
	err := filepath.WalkDir(dataDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(contents, needle) {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan data directory: %v", err)
	}
	if !found {
		t.Fatalf("persona %s was not persisted inside the data directory", personaID)
	}
}

func snapshotTree(t *testing.T, root string) map[string][]byte {
	t.Helper()
	snap := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		snap[rel] = contents
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snap
}

func assertTreeUnchanged(t *testing.T, root string, before map[string][]byte) {
	t.Helper()
	after := snapshotTree(t, root)
	var changed []string
	for rel, contents := range before {
		updated, ok := after[rel]
		if !ok || !bytes.Equal(contents, updated) {
			changed = append(changed, rel)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			changed = append(changed, rel)
		}
	}
	if len(changed) > 0 {
		t.Fatalf("workflow storage modified files outside the data directory: %s", strings.Join(changed, ", "))
	}
}

func writeFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
}
