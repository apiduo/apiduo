package mcp

import "github.com/QuantumNous/new-api/model"

func init() {
	model.RegisterMCPMetadataProfileReader(func(modelIDs []string) (map[string]model.MCPProfileSnapshot, error) {
		if model.DB == nil || len(modelIDs) == 0 {
			return map[string]model.MCPProfileSnapshot{}, nil
		}
		if !model.DB.Migrator().HasTable(&ModelProfile{}) {
			return map[string]model.MCPProfileSnapshot{}, nil
		}
		var rows []ModelProfile
		if err := model.DB.Where("model_id IN ?", modelIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		out := make(map[string]model.MCPProfileSnapshot, len(rows))
		for _, r := range rows {
			out[r.ModelId] = model.MCPProfileSnapshot{
				Enabled: r.Enabled, Async: r.Async, Kind: r.Kind,
				MaxRefImages: r.MaxRefImages, MaxPromptChars: r.MaxPromptChars, Parameters: r.Parameters,
			}
		}
		return out, nil
	})
}
