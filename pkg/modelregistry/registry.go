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
	ID              string               `json:"id"`
	Operation       string               `json:"operation"`
	Version         int                  `json:"version"`
	Title           string               `json:"title"`
	Description     string               `json:"description"`
	EndpointTypes   []string             `json:"endpoint_types"`
	Method          string               `json:"method"`
	Path            string               `json:"path"`
	Execution       string               `json:"execution"`
	AsyncOperation  *AsyncOperation      `json:"async_operation,omitempty"`
	StreamOperation *Route               `json:"stream_operation,omitempty"`
	ModelSelector   string               `json:"model_selector"`
	ResponseKind    string               `json:"response_kind"`
	Required        []string             `json:"required"`
	Params          map[string]ParamSpec `json:"params"`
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

var operationOrder = []string{
	"images.generate", "video.ark.create", "audio.speech", "tools.search", "tools.fetch",
	"embeddings.create", "rerank", "messages.create", "gemini.generate", "responses.create", "chat.completions",
}

func CompareOperations(a, b string) int {
	return slices.Index(operationOrder, a) - slices.Index(operationOrder, b)
}

func compareTemplates(a, b Template) int {
	if rank := CompareOperations(a.Operation, b.Operation); rank != 0 {
		return rank
	}
	return a.Version - b.Version
}

func (tpl Template) validSelector() bool {
	model, present := tpl.Params["model"]
	required := slices.Contains(tpl.Required, "model")
	switch tpl.ModelSelector {
	case "body":
		return model.Type == "string" && required && !strings.ContainsAny(tpl.Path, "{}") && tpl.StreamOperation == nil
	case "none":
		return !present && !required && !strings.ContainsAny(tpl.Path, "{}") && tpl.StreamOperation == nil
	case "path":
		if tpl.Operation != "gemini.generate" || present || required || tpl.Execution != "sync" || !validModelPath(tpl.Path) {
			return false
		}
		route := tpl.StreamOperation
		return route == nil || route.Method != "" && validModelPath(route.Path)
	}
	return false
}

func validModelPath(path string) bool {
	before, after, ok := strings.Cut(path, "{model}")
	return ok && strings.HasSuffix(before, "/") && !strings.ContainsAny(before+after, "{}") &&
		(after == "" || strings.ContainsAny(after[:1], ":/?"))
}

func validateRegistration(tpl Template) {
	if !slices.Contains(operationOrder, tpl.Operation) {
		panic("unregistered operation: " + tpl.Operation)
	}
	if tpl.Path == "" || tpl.Method == "" || tpl.EndpointTypes == nil || tpl.Title == "" || tpl.ResponseKind == "" || !tpl.validSelector() {
		panic("invalid template: " + tpl.ID)
	}
	if _, issues := Resolve(tpl, Delta{}); len(issues) > 0 {
		panic(fmt.Sprintf("%s: %v", tpl.ID, issues))
	}
}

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
		validateRegistration(tpl)
		templates = append(templates, tpl)
	}
	slices.SortStableFunc(templates, compareTemplates)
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
	for _, tpl := range templates {
		validateRegistration(tpl)
	}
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
	out := append(slices.Clone(base), extra...)
	slices.SortStableFunc(out, compareTemplates)
	return out
}

func init() { baseTemplates() }

// ListTemplates returns a copy of the list. Nested template data is read-only.
func ListTemplates() []Template {
	in := allTemplates()
	out := make([]Template, len(in))
	for i, tpl := range in {
		out[i] = cloneTemplate(tpl)
	}
	return out
}

func GetTemplate(id string) (Template, bool) {
	for _, tpl := range allTemplates() {
		if tpl.ID == id {
			return cloneTemplate(tpl), true
		}
	}
	return Template{}, false
}

func LatestForOperation(op string) (Template, bool) {
	var latest Template
	for _, tpl := range allTemplates() {
		if tpl.Operation == op && tpl.Version > latest.Version {
			latest = cloneTemplate(tpl)
		}
	}
	return latest, latest.Version > 0
}

func cloneTemplate(tpl Template) Template {
	tpl.EndpointTypes = slices.Clone(tpl.EndpointTypes)
	tpl.Required = slices.Clone(tpl.Required)
	if tpl.AsyncOperation != nil {
		cp := *tpl.AsyncOperation
		tpl.AsyncOperation = &cp
	}
	tpl.StreamOperation = clonePtr(tpl.StreamOperation)
	if tpl.Params != nil {
		cp := make(map[string]ParamSpec, len(tpl.Params))
		for k, p := range tpl.Params {
			cp[k] = cloneParamSpec(p)
		}
		tpl.Params = cp
	}
	return tpl
}

func cloneParamSpec(p ParamSpec) ParamSpec {
	p.Enum = cloneValue(p.Enum).([]any)
	if p.Enum == nil {
		p.Enum = nil
	}
	p.Min, p.Max = clonePtr(p.Min), clonePtr(p.Max)
	p.MinChars, p.MaxChars = clonePtr(p.MinChars), clonePtr(p.MaxChars)
	p.MinItems, p.MaxItems = clonePtr(p.MinItems), clonePtr(p.MaxItems)
	p.MinPixels, p.MaxPixels = clonePtr(p.MinPixels), clonePtr(p.MaxPixels)
	p.Default = cloneValue(p.Default)
	p.Example = cloneValue(p.Example)
	p.EnumLabels = cloneEnumLabels(p.EnumLabels)
	if p.Properties != nil {
		props := make(map[string]ParamSpec, len(p.Properties))
		for k, sub := range p.Properties {
			props[k] = cloneParamSpec(sub)
		}
		p.Properties = props
	}
	return p
}

func (tpl Template) MatchingEndpoint(types []string) string {
	for _, name := range tpl.EndpointTypes {
		if slices.Contains(types, name) {
			return name
		}
	}
	return ""
}

func DeriveTemplates(endpointTypes []string) []Template {
	var out []Template
	templates := allTemplates()
	for i, tpl := range templates {
		if i+1 < len(templates) && templates[i+1].Operation == tpl.Operation {
			continue
		}
		if tpl.MatchingEndpoint(endpointTypes) != "" {
			out = append(out, tpl)
		}
	}
	return out
}

func DeriveTemplate(endpointTypes []string) (Template, bool) {
	if templates := DeriveTemplates(endpointTypes); len(templates) > 0 {
		return templates[0], true
	}
	return Template{}, false
}
