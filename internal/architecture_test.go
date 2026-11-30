package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/NgMinPhuc/Interview-service"

// importsOf returns the imports of the non-test Go files under dir, as file -> import paths.
func importsOf(t *testing.T, dir string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			out[path] = append(out[path], p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", dir, err)
	}
	if len(out) == 0 {
		t.Fatalf("no Go files found under %s (test is looking in the wrong place)", dir)
	}
	return out
}

func isStdlib(p string) bool { return !strings.Contains(strings.SplitN(p, "/", 2)[0], ".") }

func assertNoImport(t *testing.T, layer string, forbidden func(string) (bool, string)) {
	t.Helper()
	for file, imps := range importsOf(t, layer) {
		for _, p := range imps {
			if bad, why := forbidden(p); bad {
				t.Errorf("%s imports %s: %s", file, p, why)
			}
		}
	}
}

func TestDomainImportsOnlyTheStandardLibrary(t *testing.T) {
	assertNoImport(t, "domain", func(p string) (bool, string) {
		return !isStdlib(p), "domain must depend on the standard library only"
	})
}

func TestApplicationDoesNotImportOuterLayers(t *testing.T) {
	assertNoImport(t, "application", func(p string) (bool, string) {
		for _, outer := range []string{"/internal/infrastructure", "/internal/api", "/gen/", "/internal/testsupport"} {
			if strings.HasPrefix(p, module) && strings.Contains(p+"/", outer) {
				return true, "application may depend only on domain and its own ports"
			}
		}
		for _, vendor := range []string{"google.golang.org/grpc", "google.golang.org/protobuf", "github.com/jackc/", "github.com/pressly/"} {
			if strings.HasPrefix(p, vendor) {
				return true, "vendor transport/driver imports belong in infrastructure or api"
			}
		}
		return false, ""
	})
}

func TestInfrastructureDoesNotImportDelivery(t *testing.T) {
	assertNoImport(t, "infrastructure", func(p string) (bool, string) {
		return strings.HasPrefix(p, module+"/internal/api"), "infrastructure must not depend on the delivery layer"
	})
}

func TestDeliveryDoesNotImportInfrastructure(t *testing.T) {
	assertNoImport(t, "api", func(p string) (bool, string) {
		return strings.HasPrefix(p, module+"/internal/infrastructure"), "delivery talks to use cases, not adapters"
	})
}
