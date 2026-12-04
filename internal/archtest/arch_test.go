// Package archtest enforces the dependency rule of the clean architecture:
// source dependencies point inward only.
//
//	errmsg    -> standard library (message catalogue, usable by all)
//	domain    -> standard library
//	app       -> domain
//	adapters  -> app, domain (never each other)
//	bootstrap -> everything
//
// Test files are exempt, so a use-case test may use the in-memory adapter.
package archtest

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
)

const module = "github.com/manab-pr/dolphin"

type pkg struct {
	ImportPath string
	Imports    []string
}

// rule says which imports the packages under a path may use.
type rule struct {
	// scope is the package path prefix the rule applies to, relative to the
	// module.
	scope string
	// allowed lists module-relative prefixes the packages may import.
	allowed []string
	// thirdParty says whether packages outside the module and the standard
	// library are allowed.
	thirdParty bool
}

var rules = []rule{
	// errmsg is the message catalogue; it imports nothing, so anyone may use it.
	{scope: "internal/errmsg", allowed: []string{}},
	{scope: "internal/domain", allowed: []string{"internal/domain", "internal/errmsg"}},
	{scope: "internal/app", allowed: []string{"internal/domain", "internal/app", "internal/errmsg"}},
	{scope: "internal/adapter/in", allowed: []string{"internal/domain", "internal/app", "internal/adapter/in", "internal/errmsg"}, thirdParty: true},
	{scope: "internal/adapter/out", allowed: []string{"internal/domain", "internal/app", "internal/adapter/out", "internal/errmsg", "migrations"}, thirdParty: true},
}

func TestDependencyRule(t *testing.T) {
	pkgs := listPackages(t)
	if len(pkgs) == 0 {
		t.Fatal("go list returned no packages")
	}
	checked := 0
	for _, p := range pkgs {
		rel, ok := relative(p.ImportPath)
		if !ok {
			continue
		}
		r, ok := ruleFor(rel)
		if !ok {
			continue
		}
		checked++
		for _, imp := range p.Imports {
			if why := violation(r, imp); why != "" {
				t.Errorf("%s imports %s: %s", rel, imp, why)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no package matched any rule; the rules are out of date")
	}
}

// TestOutboundAdaptersDoNotImportEachOther keeps each provider replaceable
// on its own. Sub-packages of one adapter may import their parent.
func TestOutboundAdaptersDoNotImportEachOther(t *testing.T) {
	const prefix = "internal/adapter/out/"
	adapterOf := func(rel string) (string, bool) {
		rest, ok := strings.CutPrefix(rel, prefix)
		if !ok {
			return "", false
		}
		name, _, _ := strings.Cut(rest, "/")
		// internal/adapter/out/internal holds helpers the outbound
		// adapters share, such as vector maths; it is no adapter itself.
		return name, name != "internal"
	}
	for _, p := range listPackages(t) {
		rel, ok := relative(p.ImportPath)
		if !ok {
			continue
		}
		self, ok := adapterOf(rel)
		if !ok {
			continue
		}
		for _, imp := range p.Imports {
			impRel, ok := relative(imp)
			if !ok {
				continue
			}
			if other, ok := adapterOf(impRel); ok && other != self {
				t.Errorf("%s imports another outbound adapter: %s", rel, impRel)
			}
		}
	}
}

func ruleFor(rel string) (rule, bool) {
	for _, r := range rules {
		if under(rel, r.scope) {
			return r, true
		}
	}
	return rule{}, false
}

func violation(r rule, imp string) string {
	rel, inModule := relative(imp)
	if !inModule {
		if isStdlib(imp) || r.thirdParty {
			return ""
		}
		return "only the standard library is allowed here"
	}
	for _, allowed := range r.allowed {
		if under(rel, allowed) {
			return ""
		}
	}
	return "this layer may only depend on " + strings.Join(r.allowed, ", ")
}

func relative(importPath string) (string, bool) {
	return strings.CutPrefix(importPath, module+"/")
}

func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// isStdlib reports whether an import path belongs to the standard library:
// its first element has no dot.
func isStdlib(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

func listPackages(t *testing.T) []pkg {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-json=ImportPath,Imports", module+"/...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}
	// go list prints one JSON object per package, back to back.
	var pkgs []pkg
	dec := jsontext.NewDecoder(bytes.NewReader(out))
	for {
		var p pkg
		if err := json.UnmarshalDecode(dec, &p); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("decode go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}
