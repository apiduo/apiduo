package model

import (
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"gorm.io/gorm"
)

type ModelContract struct {
	Id        int    `json:"id" gorm:"primaryKey"`
	ModelId   int    `json:"model_id" gorm:"not null;uniqueIndex:uk_apiduo_model_contract_model"`
	ModelName string `json:"model_name" gorm:"size:191;not null;default:''"`
	Template  string `json:"template" gorm:"size:64;not null;default:''"`
	Delta     string `json:"delta" gorm:"type:text"`
	Revision  int64  `json:"revision" gorm:"not null;default:1"`
	CreatedAt int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt int64  `json:"updated_at" gorm:"bigint"`
	DeletedAt int64  `json:"-" gorm:"not null;default:0"`
}

func (ModelContract) TableName() string { return "apiduo_model_contracts" }

// The database stores canonical JSON text. The authoring API accepts and returns an object.
func (row ModelContract) MarshalJSON() ([]byte, error) {
	type record ModelContract
	return common.Marshal(struct {
		record
		Delta common.RawMessage `json:"delta"`
	}{record(row), common.RawMessage(row.Delta)})
}

func EnsureModelContractSchema() error {
	if DB == nil {
		return errors.New("main database is not initialized")
	}
	return DB.AutoMigrate(&ModelContract{})
}

var (
	ErrModelContractModelNotFound    = errors.New("Model not found")
	ErrModelContractModelNotConcrete = errors.New("Contracts require a concrete model")
)

type ModelContractInvalidError struct{ Issues []modelregistry.Issue }

func (*ModelContractInvalidError) Error() string { return "Invalid model contract" }

type ModelContractConflictError struct{ CurrentRevision int64 }

func (*ModelContractConflictError) Error() string {
	return "Contract changed. Read the current revision and retry."
}

// A join resolves renames and excludes soft-deleted models and metadata rules.
func liveContracts() *gorm.DB {
	return DB.Model(&Model{}).
		Joins("JOIN apiduo_model_contracts c ON c.model_id = models.id AND c.deleted_at = 0").
		Where("models.name_rule = ?", NameRuleExact).
		Select("c.id, c.model_id, models.model_name, c.template, c.delta, c.revision, c.created_at, c.updated_at")
}

func findModelContract(q *gorm.DB) (*ModelContract, error) {
	var row ModelContract
	res := q.Limit(1).Find(&row)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	row.normalizeDelta()
	return &row, nil
}

func (row *ModelContract) normalizeDelta() {
	if strings.TrimSpace(row.Delta) == "" {
		row.Delta = "{}"
	}
}

func GetModelContract(modelId int) (*ModelContract, error) {
	return findModelContract(liveContracts().Where("models.id = ?", modelId))
}

func ListModelContracts() ([]ModelContract, error) {
	var rows []ModelContract
	err := liveContracts().Order("models.id").Find(&rows).Error
	for i := range rows {
		rows[i].normalizeDelta()
	}
	return rows, err
}

func GetModelByName(name string) (*Model, error) {
	return getModelByName(DB, name)
}

func getModelByName(db *gorm.DB, name string) (*Model, error) {
	var m Model
	err := db.Where("model_name = ?", name).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && m.ModelName != name {
		return nil, ErrModelContractModelNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func contractModel(db *gorm.DB, id int) (*Model, error) {
	var m Model
	err := db.Where("id = ?", id).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrModelContractModelNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

type resolvedContract struct {
	effective   *modelregistry.Effective
	summary     modelregistry.ContractSummary
	delta       modelregistry.Delta
	issues      []modelregistry.Issue
	diagnostics []modelregistry.Diagnostic
}

func (row ModelContract) resolveForModel(m *Model, evidence ContractEndpointEvidence) resolvedContract {
	var r resolvedContract
	tpl, found := modelregistry.GetTemplate(row.Template)
	if !found {
		r.issues = []modelregistry.Issue{{Code: "TEMPLATE_NOT_FOUND", Field: "template", Message: "Template not found.", Hint: "Choose an ID from the template list."}}
		return r
	}
	r.delta, r.issues = modelregistry.DecodeDelta([]byte(row.Delta))
	if len(r.issues) > 0 {
		return r
	}
	if modelregistry.IsConversation(tpl.Operation) && slices.ContainsFunc(evidence.converted, func(typ constant.EndpointType) bool { return slices.Contains(tpl.EndpointTypes, string(typ)) }) {
		r.issues = []modelregistry.Issue{{Code: "PROTOCOL_CONVERSION_LOSS", Field: "endpoints", Message: "This route requires protocol conversion.", Hint: "Confirm a native route before publishing this operation."}}
		return r
	}
	facts := contractModelFacts(m, tpl.Operation, evidence)
	r.effective, r.issues, r.diagnostics = modelregistry.ResolveForModel(tpl, r.delta, facts)
	if len(r.issues) == 0 {
		r.summary, r.issues = modelregistry.BuildSummary(*r.effective, m.ModelName)
	}
	return r
}

func (row ModelContract) Outdated() bool {
	op, v, ok := modelregistry.SplitTemplateID(row.Template)
	if !ok {
		return false
	}
	latest, ok := modelregistry.LatestForOperation(op)
	return ok && latest.Version > v
}

func lockedContract(tx *gorm.DB, id int) (ModelContract, error) {
	var row ModelContract
	err := lockForUpdate(tx).Where("model_id = ?", id).Limit(1).Find(&row).Error
	return row, err
}

func (row ModelContract) activeRevision() int64 {
	if row.DeletedAt != 0 {
		return 0
	}
	return row.Revision
}

func SaveModelContract(modelId int, expectedRevision int64, templateID, deltaJSON string) (*ModelContract, error) {
	var saved *ModelContract
	err := metadataTransaction(func(tx *gorm.DB) error {
		var err error
		saved, err = saveModelContractTx(tx, modelId, expectedRevision, templateID, deltaJSON)
		return err
	})
	if err != nil {
		return nil, err
	}
	RefreshPricing()
	return saved, nil
}

// saveModelContractTx runs the contract optimistic-lock write inside an existing
// transaction so batch callers (ApplyMetadataMigration) get atomic all-or-nothing
// semantics without copying lock order or validation rules. Caller calls RefreshPricing once after commit.
func saveModelContractTx(tx *gorm.DB, modelId int, expectedRevision int64, templateID, deltaJSON string) (*ModelContract, error) {
	var saved ModelContract
	m, err := contractModel(lockForUpdate(tx), modelId)
	if err != nil {
		return nil, err
	}
	if m.NameRule != NameRuleExact {
		return nil, ErrModelContractModelNotConcrete
	}
	current, err := lockedContract(tx, modelId)
	if err != nil {
		return nil, err
	}
	if revision := current.activeRevision(); expectedRevision != revision {
		return nil, &ModelContractConflictError{revision}
	}
	if current.Revision == math.MaxInt64 {
		return nil, errors.New("model contract revision exhausted")
	}
	saved = ModelContract{ModelId: modelId, ModelName: m.ModelName, Template: templateID, Delta: deltaJSON}
	resolved := saved.resolveForModel(m, ContractEvidenceFor(m.ModelName))
	if len(resolved.issues) > 0 {
		return nil, &ModelContractInvalidError{resolved.issues}
	}
	raw, err := resolved.delta.CanonicalJSON()
	if err != nil {
		return nil, err
	}
	saved.Delta = string(raw)
	saved.UpdatedAt = time.Now().Unix()
	saved.Revision = current.Revision + 1
	saved.Id, saved.CreatedAt = current.Id, current.CreatedAt
	if expectedRevision == 0 {
		saved.CreatedAt = saved.UpdatedAt
	}
	if current.Id == 0 {
		return &saved, tx.Create(&saved).Error
	}
	res := tx.Model(&ModelContract{}).Where("id = ? AND revision = ? AND deleted_at = ?", current.Id, current.Revision, current.DeletedAt).
		Select("model_name", "template", "delta", "revision", "created_at", "updated_at", "deleted_at").Updates(&saved)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		latest, err := lockedContract(tx, modelId)
		if err != nil {
			return nil, err
		}
		return nil, &ModelContractConflictError{latest.activeRevision()}
	}
	return &saved, nil
}

func DeleteModelContract(modelId int, expectedRevision int64) error {
	err := metadataTransaction(func(tx *gorm.DB) error {
		return deleteModelContractTx(tx, modelId, expectedRevision)
	})
	if err != nil {
		return err
	}
	RefreshPricing()
	return nil
}

func deleteModelContractTx(tx *gorm.DB, modelId int, expectedRevision int64) error {
	if _, err := contractModel(lockForUpdate(tx), modelId); err != nil {
		return err
	}
	row, err := lockedContract(tx, modelId)
	if err != nil || row.Id == 0 || row.DeletedAt != 0 {
		return err
	}
	if expectedRevision != 0 && expectedRevision != row.Revision {
		return &ModelContractConflictError{row.Revision}
	}
	now := time.Now().Unix()
	return tx.Model(&row).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error
}

type ContractView struct {
	Operations           []modelregistry.ContractSummary `json:"operations,omitempty"`
	Candidates           []ContractCandidate             `json:"candidates,omitempty"`
	Diagnostics          []modelregistry.Diagnostic      `json:"diagnostics,omitempty"`
	SelectedOperation    string                          `json:"selected_operation,omitempty"`
	OverrideOperation    string                          `json:"override_operation,omitempty"`
	CanSaveIndependently bool                            `json:"can_save_independently"`
	RequestExample       *modelregistry.RequestExample   `json:"-"`
	ModelId              int                             `json:"model_id"`
	ModelName            string                          `json:"model_name"`
	AliasOf              string                          `json:"alias_of,omitempty"`
	EndpointTypes        []string                        `json:"endpoint_types"`
	TemplateID           string                          `json:"template_id,omitempty"`
	TemplateSource       string                          `json:"template_source,omitempty"`
	InheritedFrom        string                          `json:"inherited_from,omitempty"`
	Outdated             bool                            `json:"outdated"`
	Contract             *ModelContract                  `json:"contract"`
	Effective            *modelregistry.Effective        `json:"effective,omitempty"`
	JSONSchema           map[string]any                  `json:"json_schema,omitempty"`
	Example              map[string]any                  `json:"example,omitempty"`
	MCPParameters        map[string]any                  `json:"mcp_parameters,omitempty"`
}

func (m *Model) ContractEndpointTypes(supported []constant.EndpointType) []string {
	names, _ := declaredEndpointNames(m.Endpoints)
	types := make([]string, 0, len(names)+len(supported))
	types = append(types, names...)
	for _, ep := range supported {
		types = append(types, string(ep))
	}
	slices.Sort(types)
	return slices.Compact(types)
}

// Sora and Ark share openai-video. Only a declared Ark path justifies implicit selection.
func (m *Model) ContractDerivationTypes(types []string) []string {
	const video = string(constant.EndpointTypeOpenAIVideo)
	i := slices.Index(types, video)
	if i < 0 {
		return types
	}
	var endpoints map[string]any
	if common.UnmarshalJsonStr(m.Endpoints, &endpoints) == nil {
		path, _ := endpoints[video].(string)
		if details, ok := endpoints[video].(map[string]any); ok {
			path, _ = details["path"].(string)
		}
		if strings.Contains(path, "/contents/generations/tasks") {
			return types
		}
	}
	return slices.Delete(slices.Clone(types), i, i+1)
}

func (v *ContractView) project() {
	if v.Effective == nil {
		return
	}
	v.JSONSchema = modelregistry.JSONSchema(*v.Effective)
	v.Example = modelregistry.Example(*v.Effective, v.ModelName)
	v.MCPParameters = modelregistry.MCPParameters(*v.Effective)
}

func PreviewModelContract(modelId int, templateID, deltaJSON string) (*ContractView, error) {
	m, err := contractModel(DB, modelId)
	if err != nil {
		return nil, err
	}
	draft := ModelContract{ModelId: modelId, Template: templateID, Delta: deltaJSON}
	evidence := ContractEvidenceFor(m.ModelName)
	r := draft.resolveForModel(m, evidence)
	if len(r.issues) > 0 {
		return nil, &ModelContractInvalidError{r.issues}
	}
	v, err := m.readContractView(r.effective.Operation, evidence)
	if err != nil {
		return nil, err
	}
	v.TemplateID, v.Effective = templateID, r.effective
	v.Diagnostics = r.diagnostics
	req, issues := modelregistry.RequestExampleFor(*v.Effective, m.ModelName, false)
	if len(issues) > 0 {
		return nil, &ModelContractInvalidError{issues}
	}
	v.RequestExample = &req
	v.project()
	return v, nil
}

func ResolveModelContract(modelId int) (*ContractView, error) {
	return ResolveModelContractOperation(modelId, "")
}

func ResolveModelContractOperation(modelId int, operation string) (*ContractView, error) {
	m, err := contractModel(DB, modelId)
	if err != nil {
		return nil, err
	}
	v, err := m.readContractView(operation, ContractEvidenceFor(m.ModelName))
	if err != nil {
		return nil, err
	}
	v.project()
	return v, nil
}

func (m *Model) readContractView(operation string, evidence ContractEndpointEvidence) (*ContractView, error) {
	var row *ModelContract
	if m.NameRule == NameRuleExact {
		var err error
		row, err = GetModelContract(m.Id)
		if err != nil {
			return nil, err
		}
		if row == nil && m.AliasOf != "" {
			row, err = findModelContract(liveContracts().Where("models.model_name = ?", m.AliasOf))
			if err != nil {
				return nil, err
			}
			if row != nil && row.ModelName != m.AliasOf {
				row = nil
			}
		}
	}
	return m.contractView(evidence, row, operation), nil
}

// ContractOperations uses a preloaded row so authoring scans need no per-model queries.
func (m *Model) ContractOperations(row *ModelContract) *ContractView {
	return m.contractView(ContractEvidenceFor(m.ModelName), row, "")
}

func (m *Model) contractView(evidence ContractEndpointEvidence, row *ModelContract, selected string) *ContractView {
	v := &ContractView{ModelId: m.Id, ModelName: m.ModelName, AliasOf: m.AliasOf,
		EndpointTypes:     m.contractEndpoints(evidence),
		SelectedOperation: selected}
	v.Candidates = m.contractCandidates(v.EndpointTypes, evidence)
	pinned, source := "", "contract"
	multi := false
	if row != nil {
		pinned, _, _ = modelregistry.SplitTemplateID(row.Template)
		if row.ModelId == m.Id {
			v.Contract = row
			v.OverrideOperation = pinned
		} else {
			source = "alias"
		}
		if selected == "" {
			v.SelectedOperation = pinned
		}
		multi = slices.ContainsFunc(v.Candidates, func(c ContractCandidate) bool {
			return c.Operation == pinned && c.Evidence == "declared" && c.Publishable
		})
		if !slices.ContainsFunc(v.Candidates, func(c ContractCandidate) bool { return c.Operation == pinned }) {
			tpl, _ := modelregistry.GetTemplate(row.Template)
			v.Candidates = append(v.Candidates, ContractCandidate{Operation: pinned, TemplateID: row.Template, EndpointType: tpl.MatchingEndpoint(v.EndpointTypes), Evidence: "unknown", ProtocolMode: "native"})
			slices.SortStableFunc(v.Candidates, func(a, b ContractCandidate) int { return modelregistry.CompareOperations(a.Operation, b.Operation) })
		}
	}
	for i := range v.Candidates {
		c := &v.Candidates[i]
		current := ModelContract{Template: c.TemplateID}
		origin, proof := "template", c.Evidence
		if row != nil && pinned == c.Operation {
			current, origin, proof = *row, source, "explicit"
			if c.Evidence == "conflict" {
				c.Evidence = "unknown"
			}
			c.TemplateID, c.Publishable, c.Reason, c.ProtocolMode = row.Template, true, "", "native"
		} else if !c.Publishable {
			v.Diagnostics = append(v.Diagnostics, modelregistry.Diagnostic{Code: c.Reason, Severity: "warn", Field: "endpoints", Operation: c.Operation, Message: "The endpoint does not confirm a native operation.", Hint: "Check this model's declared method and path."})
			continue
		} else if row != nil && (!multi || c.Evidence != "declared") {
			c.Publishable, c.Reason = false, "OVERRIDE_EXCLUSIVE"
			if selected != c.Operation {
				continue
			}
		}
		if v.SelectedOperation == "" {
			v.SelectedOperation = c.Operation
		}
		chosen := v.SelectedOperation == c.Operation
		if chosen {
			v.TemplateID, v.TemplateSource, v.Outdated = current.Template, origin, current.Outdated()
			if origin == "alias" {
				v.InheritedFrom = current.ModelName
			}
		}
		r := current.resolveForModel(m, evidence)
		v.Diagnostics = append(v.Diagnostics, r.diagnostics...)
		if len(r.issues) > 0 {
			for _, problem := range r.issues {
				v.Diagnostics = append(v.Diagnostics, problem.Diagnostic(c.Operation))
			}
			if r.issues[0].Code != "MODEL_PATH_INVALID" || origin != "template" {
				c.Publishable, c.Evidence, c.Reason = false, "conflict", r.issues[0].Code
				continue
			}
		}
		if chosen {
			v.Effective = r.effective
		}
		if c.Publishable {
			r.summary.Source, r.summary.Evidence, r.summary.EndpointType, r.summary.ProtocolMode = origin, proof, c.EndpointType, "native"
			if origin == "contract" {
				r.summary.Verified = true
				r.summary.Provenance = appendProvenanceUnique(r.summary.Provenance, "operator_delta")
			}
			v.Operations = append(v.Operations, r.summary)
		}
	}
	v.CanSaveIndependently = m.NameRule == NameRuleExact && (v.OverrideOperation == "" || v.OverrideOperation == v.SelectedOperation)
	return v
}

// RefreshPricing already holds modelSupportEndpointsLock. Use only the supplied snapshot.
func attachModelContracts(entries []Pricing, metaMap map[string]*Model, evidence map[string]ContractEndpointEvidence) {
	for i := range entries {
		entries[i].OperationContracts = nil
	}
	if len(entries) == 0 {
		return
	}
	// Pricing warms up before route registration migrates new and pre-tombstone databases.
	if !DB.Migrator().HasColumn(&ModelContract{}, "deleted_at") {
		return
	}
	rows, err := ListModelContracts()
	if err != nil {
		common.SysError(common.LogText("load model contracts for pricing: %v", err))
		return
	}
	byID := make(map[int]*ModelContract, len(rows))
	byName := make(map[string]*ModelContract, len(rows))
	for i := range rows {
		byID[rows[i].ModelId] = &rows[i]
		byName[rows[i].ModelName] = &rows[i]
	}
	for i := range entries {
		entry := &entries[i]
		m := Model{ModelName: entry.ModelName}
		var row *ModelContract
		if meta := metaMap[entry.ModelName]; meta != nil {
			m = *meta
			m.ModelName = entry.ModelName
			if m.NameRule == NameRuleExact {
				row = byID[m.Id]
				if row == nil && m.AliasOf != "" {
					row = byName[m.AliasOf]
				}
			}
		}
		facts, found := evidence[m.ModelName]
		if !found {
			facts.SupportedTypes = entry.SupportedEndpointTypes
		}
		view := m.contractView(facts, row, "")
		for _, d := range view.Diagnostics {
			if d.Severity == "blocker" {
				common.SysError(common.LogText("invalid model contract for model %d: %s %s", m.Id, d.Operation, d.Code))
			}
		}
		entry.OperationContracts = view.Operations
	}
}

func AttachModelContracts(entries []Pricing, metaMap map[string]*Model) {
	attachModelContracts(entries, metaMap, nil)
}

func appendProvenanceUnique(list []string, item string) []string {
	for _, v := range list {
		if v == item {
			return list
		}
	}
	return append(list, item)
}
