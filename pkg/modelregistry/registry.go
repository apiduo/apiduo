package modelregistry

import (
	"bytes"
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

type Route struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

type AsyncOperation struct {
	Route
	Poll Route `json:"poll"`
}

type Template struct {
	ID             string               `json:"id"`
	Operation      string               `json:"operation"`
	Version        int                  `json:"version"`
	Title          string               `json:"title"`
	Description    string               `json:"description"`
	EndpointTypes  []string             `json:"endpoint_types"`
	Method         string               `json:"method"`
	Path           string               `json:"path"`
	Execution      string               `json:"execution"`
	AsyncOperation *AsyncOperation      `json:"async_operation,omitempty"`
	ModelSelector  string               `json:"model_selector"`
	ResponseKind   string               `json:"response_kind"`
	Required       []string             `json:"required"`
	Params         map[string]ParamSpec `json:"params"`
}

//go:embed templates/*.json
var files embed.FS
var operationName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

func SplitTemplateID(id string) (string, int, bool) {
	op, raw, found := strings.Cut(id, "@")
	n, err := strconv.Atoi(raw)
	if !found || !operationName.MatchString(op) || err != nil || n < 1 || strconv.Itoa(n) != raw {
		return "", 0, false
	}
	return op, n, true
}

// Registration order also determines precedence when more than one endpoint matches.
func loadTemplates() []Template {
	names, err := files.ReadDir("templates")
	if err != nil {
		panic(err)
	}
	templates := make([]Template, 0, len(names))
	for _, f := range names {
		raw, err := files.ReadFile("templates/" + f.Name())
		if err != nil {
			panic(err)
		}
		var tpl Template
		if err := common.DecodeJsonStrict(bytes.NewReader(raw), &tpl); err != nil {
			panic(fmt.Errorf("%s: %w", f.Name(), err))
		}
		op, version, ok := SplitTemplateID(tpl.ID)
		if !ok || op != tpl.Operation || version != tpl.Version || tpl.ID+".json" != f.Name() {
			panic("invalid template ID: " + f.Name())
		}
		if tpl.Path == "" || tpl.Method == "" || tpl.EndpointTypes == nil || tpl.Title == "" || tpl.ResponseKind == "" ||
			(tpl.ModelSelector != "body" && tpl.ModelSelector != "none") || (tpl.ModelSelector == "body") != slices.Contains(tpl.Required, "model") {
			panic("invalid template: " + f.Name())
		}
		if _, issues := Resolve(tpl, Delta{}); len(issues) > 0 {
			panic(fmt.Sprintf("%s: %v", tpl.ID, issues))
		}
		templates = append(templates, tpl)
	}
	order := []string{"images.generate", "video.ark.create", "audio.speech", "tools.search"}
	slices.SortStableFunc(templates, func(a, b Template) int {
		return slices.Index(order, a.Operation) - slices.Index(order, b.Operation)
	})
	return templates
}

var baseTemplates = sync.OnceValue(loadTemplates)

var (
	extraTemplatesMu sync.RWMutex
	// extraTemplates only carries templates registered by WithExtraTemplatesForTest
	// so tests in other packages can exercise version upgrades.
	extraTemplates []Template
)

// WithExtraTemplatesForTest registers extra template versions for tests outside
// this package (for example an images.generate@2 upgrade). The returned function
// restores the previous set. Production code never calls it.
func WithExtraTemplatesForTest(templates ...Template) func() {
	extraTemplatesMu.Lock()
	prev := extraTemplates
	extraTemplates = append(slices.Clone(prev), templates...)
	extraTemplatesMu.Unlock()
	return func() {
		extraTemplatesMu.Lock()
		extraTemplates = prev
		extraTemplatesMu.Unlock()
	}
}

func allTemplates() []Template {
	extraTemplatesMu.RLock()
	extra := slices.Clone(extraTemplates)
	extraTemplatesMu.RUnlock()
	base := baseTemplates()
	if len(extra) == 0 {
		return base
	}
	order := []string{"images.generate", "video.ark.create", "audio.speech", "tools.search"}
	out := append(slices.Clone(base), extra...)
	slices.SortStableFunc(out, func(a, b Template) int {
		if rank := slices.Index(order, a.Operation) - slices.Index(order, b.Operation); rank != 0 {
			return rank
		}
		return a.Version - b.Version
	})
	return out
}

func init() { baseTemplates() }

// ListTemplates returns a copy of the list. Nested template data is read-only.
func ListTemplates() []Template { return slices.Clone(allTemplates()) }

func GetTemplate(id string) (Template, bool) {
	for _, tpl := range allTemplates() {
		if tpl.ID == id {
			return tpl, true
		}
	}
	return Template{}, false
}

func LatestForOperation(op string) (Template, bool) {
	var latest Template
	for _, tpl := range allTemplates() {
		if tpl.Operation == op && tpl.Version > latest.Version {
			latest = tpl
		}
	}
	return latest, latest.Version > 0
}

func (tpl Template) MatchingEndpoint(types []string) string {
	for _, name := range tpl.EndpointTypes {
		if slices.Contains(types, name) {
			return name
		}
	}
	return ""
}

func DeriveTemplate(endpointTypes []string) (Template, bool) {
	for _, tpl := range allTemplates() {
		if tpl.MatchingEndpoint(endpointTypes) == "" {
			continue
		}
		if latest, _ := LatestForOperation(tpl.Operation); latest.ID == tpl.ID {
			return tpl, true
		}
	}
	return Template{}, false
}
