package advancedcustom

import "testing"

// 客户要 8K、基座只出 4K：入站按 max_output 放行，发基座前截到 base_max_size。
// 倍率不在这里算 —— 步骤的 target 是 8K，`Prepare` 拿实际产物 4K 推出 2x。
func TestCanonicalAllowsRequestedSizeAboveBaseWhenEnhanceCoversIt(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"8192x8192"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	canonical.outputLimit = 8192
	canonical.baseLimit = 4096
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize() = %v, want the 8K request to be accepted", err)
	}
	canonical.clampToBase()
	if got, _ := canonical.fields["size"].(string); got != "4096x4096" {
		t.Fatalf("size = %q, want the base limit 4096x4096", got)
	}
}

// 没开编排时 8K 仍要 400：再往上没有档位可给，静默截断等于骗客户。
func TestCanonicalRejectsSizeAboveBaseWithoutEnhance(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"8192x8192"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	if err := canonical.normalize(); err == nil {
		t.Fatal("normalize() = nil, want a rejection for 8K without pipeline enhancement")
	}
}

// 截断按原比例缩另一条边，不能把 16:8 截成正方形。
func TestClampToBaseKeepsAspectRatio(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"8192x4096"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	canonical.outputLimit = 8192
	canonical.baseLimit = 4096
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize() = %v", err)
	}
	canonical.clampToBase()
	if got, _ := canonical.fields["size"].(string); got != "4096x2048" {
		t.Fatalf("size = %q, want 4096x2048", got)
	}
}

// 请求本来就不超过基座时不动它：多一次改写就多一次语义漂移。
func TestClampToBaseLeavesFittingSize(t *testing.T) {
	canonical, err := canonicalFromJSON([]byte(`{"model":"m","prompt":"p","size":"2048x1536"}`))
	if err != nil {
		t.Fatalf("canonicalFromJSON() = %v", err)
	}
	canonical.baseLimit = 4096
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize() = %v", err)
	}
	canonical.clampToBase()
	if got, _ := canonical.fields["size"].(string); got != "2048x1536" {
		t.Fatalf("size = %q, want the client value untouched", got)
	}
}
