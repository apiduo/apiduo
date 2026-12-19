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

func (row ModelContract) resolve() (*modelregistry.Effective, modelregistry.Delta, error) {
	tpl, found := modelregistry.GetTemplate(row.Template)
	if !found {
		return nil, modelregistry.Delta{}, &ModelContractInvalidError{[]modelregistry.Issue{{Code: "TEMPLATE_NOT_FOUND", Field: "template", Message: "Template not found.", Hint: "Choose an ID from the template list."}}}
	}
	delta, issues := modelregistry.DecodeDelta([]byte(row.Delta))
	if len(issues) > 0 {
		return nil, delta, &ModelContractInvalidError{issues}
	}
	eff, issues := modelregistry.Resolve(tpl, delta)
	if len(issues) > 0 {
		return nil, delta, &ModelContractInvalidError{issues}
	}
	return eff, delta, nil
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
	var saved ModelContract
	err := metadataTransaction(func(tx *gorm.DB) error {
		m, err := contractModel(lockForUpdate(tx), modelId)
		if err != nil {
			return err
		}
		if m.NameRule != NameRuleExact {
			return ErrModelContractModelNotConcrete
		}
		current, err := lockedContract(tx, modelId)
		if err != nil {
			return err
		}
		if revision := current.activeRevision(); expectedRevision != revision {
			return &ModelContractConflictError{revision}
		}
		if current.Revision == math.MaxInt64 {
			return errors.New("model contract revision exhausted")
		}
		saved = ModelContract{ModelId: modelId, ModelName: m.ModelName, Template: templateID, Delta: deltaJSON}
		_, delta, err := saved.resolve()
		if err != nil {
			return err
		}
		raw, err := delta.CanonicalJSON()
		if err != nil {
			return err
		}
		saved.Delta = string(raw)
		saved.UpdatedAt = time.Now().Unix()
		saved.Revision = current.Revision + 1
		saved.Id, saved.CreatedAt = current.Id, current.CreatedAt
		if expectedRevision == 0 {
			saved.CreatedAt = saved.UpdatedAt
		}
		if current.Id == 0 {
			return tx.Create(&saved).Error
		}
		res := tx.Model(&ModelContract{}).Where("id = ? AND revision = ? AND deleted_at = ?", current.Id, current.Revision, current.DeletedAt).
			Select("model_name", "template", "delta", "revision", "created_at", "updated_at", "deleted_at").Updates(&saved)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			latest, err := lockedContract(tx, modelId)
			if err != nil {
				return err
			}
			return &ModelContractConflictError{latest.activeRevision()}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	RefreshPricing()
	return &saved, nil
}

func DeleteModelContract(modelId int, expectedRevision int64) error {
	err := metadataTransaction(func(tx *gorm.DB) error {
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
	})
	if err != nil {
		return err
	}
	RefreshPricing()
	return nil
}

type ContractView struct {
	ModelId        int                      `json:"model_id"`
	ModelName      string                   `json:"model_name"`
	AliasOf        string                   `json:"alias_of,omitempty"`
	EndpointTypes  []string                 `json:"endpoint_types"`
	TemplateID     string                   `json:"template_id,omitempty"`
	TemplateSource string                   `json:"template_source,omitempty"`
	InheritedFrom  string                   `json:"inherited_from,omitempty"`
	Outdated       bool                     `json:"outdated"`
	Contract       *ModelContract           `json:"contract"`
	Effective      *modelregistry.Effective `json:"effective,omitempty"`
	JSONSchema     map[string]any           `json:"json_schema,omitempty"`
	Example        map[string]any           `json:"example,omitempty"`
	MCPParameters  map[string]any           `json:"mcp_parameters,omitempty"`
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

func (v *ContractView) project(row ModelContract) error {
	eff, _, err := row.resolve()
	if err != nil {
		return err
	}
	v.TemplateID = row.Template
	v.Outdated = row.Outdated()
	v.Effective = eff
	v.JSONSchema = modelregistry.JSONSchema(*eff)
	v.Example = modelregistry.Example(*eff, v.ModelName)
	v.MCPParameters = modelregistry.MCPParameters(*eff)
	return nil
}

func PreviewModelContract(modelId int, templateID, deltaJSON string) (*ContractView, error) {
	m, err := contractModel(DB, modelId)
	if err != nil {
		return nil, err
	}
	v := &ContractView{ModelId: m.Id, ModelName: m.ModelName}
	if err := v.project(ModelContract{Template: templateID, Delta: deltaJSON}); err != nil {
		return nil, err
	}
	return v, nil
}

func ResolveModelContract(modelId int) (*ContractView, error) {
	m, err := contractModel(DB, modelId)
	if err != nil {
		return nil, err
	}
	v := &ContractView{
		ModelId: m.Id, ModelName: m.ModelName, AliasOf: m.AliasOf,
		EndpointTypes: m.ContractEndpointTypes(GetModelSupportEndpointTypes(m.ModelName)),
	}
	if m.NameRule == NameRuleExact {
		v.Contract, err = GetModelContract(modelId)
		if err != nil {
			return nil, err
		}
		if v.Contract != nil {
			v.TemplateSource = "contract"
			return v, v.project(*v.Contract)
		}
		if m.AliasOf != "" {
			row, err := findModelContract(liveContracts().Where("models.model_name = ?", m.AliasOf))
			if err != nil {
				return nil, err
			}
			if row != nil && row.ModelName == m.AliasOf {
				v.TemplateSource = "alias"
				v.InheritedFrom = row.ModelName
				return v, v.project(*row)
			}
		}
	}
	tpl, ok := modelregistry.DeriveTemplate(m.ContractDerivationTypes(v.EndpointTypes))
	if !ok {
		return v, nil
	}
	v.TemplateSource = "template"
	return v, v.project(ModelContract{Template: tpl.ID})
}

// RefreshPricing already holds modelSupportEndpointsLock. Use only the supplied snapshot.
func attachModelContracts(entries []Pricing, metaMap map[string]*Model) {
	for i := range entries {
		entries[i].OperationContracts = nil
	}
	if len(entries) == 0 || len(metaMap) == 0 {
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
	templates := modelregistry.ListTemplates()
	for i := range entries {
		entry := &entries[i]
		meta := metaMap[entry.ModelName]
		if meta == nil {
			continue
		}
		types := meta.ContractEndpointTypes(entry.SupportedEndpointTypes)
		var row *ModelContract
		source := "contract"
		if meta.NameRule == NameRuleExact {
			row = byID[meta.Id]
			if row == nil && meta.AliasOf != "" {
				row = byName[meta.AliasOf]
				source = "alias"
			}
		}
		if row != nil {
			eff, _, err := row.resolve()
			if err != nil {
				common.SysError(common.LogText("invalid model contract for model %d", row.ModelId))
				continue
			}
			summary := modelregistry.SummaryFor(*eff, entry.ModelName)
			summary.Source = source
			tpl, _ := modelregistry.GetTemplate(row.Template)
			summary.EndpointType = tpl.MatchingEndpoint(types)
			entry.OperationContracts = []modelregistry.ContractSummary{summary}
			continue
		}
		types = meta.ContractDerivationTypes(types)
		for _, tpl := range templates {
			endpoint := tpl.MatchingEndpoint(types)
			if endpoint == "" {
				continue
			}
			latest, _ := modelregistry.LatestForOperation(tpl.Operation)
			if latest.ID != tpl.ID {
				continue
			}
			eff, _ := modelregistry.Resolve(tpl, modelregistry.Delta{})
			summary := modelregistry.SummaryFor(*eff, entry.ModelName)
			summary.EndpointType = endpoint
			entry.OperationContracts = append(entry.OperationContracts, summary)
		}
	}
}

func AttachModelContracts(entries []Pricing, metaMap map[string]*Model) {
	attachModelContracts(entries, metaMap)
}
