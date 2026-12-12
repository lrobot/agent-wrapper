package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lrobot/cld/internal/modelconfig"
	"github.com/lrobot/cld/internal/picker"
)

func TestSelectLiveCatalog(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "bad request", 400)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, `{"data":[{"id":"one","context_length":8192},{"id":"omit"},{"id":"three,latest","context_length":32768},{"id":"one"}]}`)
	}))
	defer srv.Close()
	inst := testInstance("fixture")
	inst.ModelsURL = srv.URL + "/models"
	path := filepath.Join(t.TempDir(), "selection.toml")
	if err := os.WriteFile(path, []byte("[models]\nmodel = 'one'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	want := []string{"three,latest", "one"}
	err := selectCatalog(inst, path, "fixture", func(ms []picker.Model, current []string) ([]string, error) {
		if len(ms) != 3 || !slices.Equal(current, []string{"one"}) {
			t.Fatalf("options %v current %v", ms, current)
		}
		return want, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := modelconfig.LoadModelConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.CodexCatalog(), want) {
		t.Fatalf("saved %q", cfg.CodexCatalog())
	}
	t.Setenv("CDX_PROFILE_DIR", t.TempDir())
	p, err := writeCatalog(inst.Name, cfg.Catalog, cfg.Context)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Models []catalogModel }
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Models) != 2 || doc.Models[0].Slug != want[0] || doc.Models[1].Slug != want[1] || doc.Models[0].Visibility != "list" || doc.Models[0].ContextWindow != 32768 {
		t.Fatalf("unexpected catalog %s", body)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status int
		ids    []string
		fail   bool
	}{{200, nil, false}, {200, []string{"absent"}, true}, {503, nil, true}} {
		status = tc.status
		err := selectCatalog(inst, path, "fixture", func([]picker.Model, []string) ([]string, error) { return tc.ids, nil })
		if (err != nil) != tc.fail {
			t.Fatalf("%v: %v", tc, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(before) {
			t.Fatal("previous selection changed")
		}
	}
}
