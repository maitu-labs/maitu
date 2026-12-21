package web

// v7-W5（v6 附录 C）：AI 来源的服务端加固。v6 由前端区分来源：草稿页保存时带 origin.type=ai。
// 现在草稿接口把模型产出的规则记一份哈希（落在 ai_insight 表，kind=strategy_draft_spec，保留 30 天），
// 保存时规则命中这份哈希就一律记为 AI 来源，不管请求里写的是什么：
//
//   - POST /api/strategies：命中就把来源改成 AI（origin 改成 ai，带上模型名）。
//   - PUT /api/strategies/{key}：“我的”策略的新一版命中就拒绝，提示另存为一条 AI 策略（改来源会影响已有的模拟盘绑定）。
//   - 旧接口 POST / PUT /api/custom-strategies：命中就拒绝，提示到策略库保存。
//
// 哈希只算规则本身：去掉回测区间、样本外分界、成本、执行延迟这些回测口径，以及标的的显示名称；
// 规则手改过一个数（不再是模型的原样输出）就不算命中——那是用户自己的改动，和 v6 的口径一致。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"slices"
	"strconv"

	"market-thermometer/internal/ai/insight"
	"market-thermometer/internal/backtest"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// aiDraftSpecKind 是 ai_insight 里记模型产出规则哈希的 kind（不调模型，model 为空，不计入 AI 用量）。
const aiDraftSpecKind = "strategy_draft_spec"

// aiDraftSpecVersion 是哈希口径的版本：改了归一规则就换一个，旧记录自然不再命中。
const aiDraftSpecVersion = "v1"

// customSpecFingerprint 是条件择时规则的指纹（已校验的 spec）。轮动走 rotationSpecFingerprint。
func customSpecFingerprint(spec backtest.CustomSpec) string {
	if spec.Rotation != nil {
		return rotationSpecFingerprint(*spec.Rotation)
	}
	spec.Target = backtest.CustomTarget{Kind: spec.Target.Kind, Code: spec.Target.Code, Venue: spec.Target.Venue, Market: spec.Target.Market}
	spec.From, spec.To, spec.Split, spec.CostBps, spec.ExecLag = "", "", "", 0, 0
	spec.RiskFree, spec.InitialCash, spec.RoundLots, spec.BondYields, spec.ExecutionName = "", 0, nil, nil, ""
	return fingerprint("rule", spec)
}

// rotationSpecFingerprint 是轮动规则的指纹；标的池按代码排序（顺序不影响规则）。
func rotationSpecFingerprint(spec backtest.RotationSpec) string {
	spec.Universe = slices.Clone(spec.Universe)
	slices.Sort(spec.Universe)
	spec.From, spec.To, spec.Split, spec.CostBps = "", "", "", 0
	return fingerprint("rotation", spec)
}

func fingerprint(kind string, v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(append([]byte(aiDraftSpecVersion+"|"+kind+"|"), b...))
	return hex.EncodeToString(sum[:16])
}

// draftSpecFingerprint 给草稿结果算指纹：只算校验通过的规则（校验会补默认值，保存时同样会先校验）。
func draftSpecFingerprint(res strategyDraftResult) string {
	if !res.Complete {
		return ""
	}
	switch spec := res.Spec.(type) {
	case backtest.CustomSpec:
		if backtest.ValidateCustomSpec(&spec) != nil {
			return ""
		}
		return customSpecFingerprint(spec)
	case backtest.RotationSpec:
		spec.Universe = slices.Clone(spec.Universe)
		if backtest.ValidateRotationSpec(&spec) != nil {
			return ""
		}
		return rotationSpecFingerprint(spec)
	}
	return ""
}

// recordAIDraftSpec 记下模型产出（含命中模型缓存）的规则指纹。记失败只写日志，不影响草稿。
func (s *Server) recordAIDraftSpec(ctx context.Context, res strategyDraftResult) {
	if res.Via != "model" && res.Via != "cache" {
		return
	}
	fp := draftSpecFingerprint(res)
	if fp == "" {
		return
	}
	rec := store.AIInsightRecord{Kind: aiDraftSpecKind, Subject: fp, FactsHash: aiDraftSpecVersion, Mode: insight.ModeAI,
		Text: res.Model, CreatedAt: s.now().UnixMilli()}
	if _, err := s.store.SaveAIInsight(ctx, rec); err != nil {
		log.Printf("strategy draft: 记录 AI 规则指纹失败：%v", err)
	}
}

// aiDraftSpecModel 查一个指纹是不是模型产出的；是的话返回 true 和当时的模型名。
func (s *Server) aiDraftSpecModel(ctx context.Context, fp string) (string, bool) {
	if fp == "" {
		return "", false
	}
	rec, err := s.store.LatestAIInsight(ctx, aiDraftSpecKind, fp, aiDraftSpecVersion)
	if err != nil || rec == nil {
		return "", false
	}
	return rec.Text, true
}

// specFingerprintFor 按 kind 解析保存请求里的 spec 并算指纹（解析或校验不过返回空串，交给原来的校验报错）。
func specFingerprintFor(kind string, raw json.RawMessage) string {
	switch kind {
	case registry.KindRule:
		var spec backtest.CustomSpec
		if json.Unmarshal(raw, &spec) != nil || backtest.ValidateCustomSpec(&spec) != nil {
			return ""
		}
		return customSpecFingerprint(spec)
	case registry.KindRotation:
		var spec backtest.RotationSpec
		if json.Unmarshal(raw, &spec) != nil || backtest.ValidateRotationSpec(&spec) != nil {
			return ""
		}
		return rotationSpecFingerprint(spec)
	}
	return ""
}

// errAIDraftSpecUpdate 是“我的”策略的新一版命中 AI 指纹时的提示。
const errAIDraftSpecUpdate = "这一版是 AI 生成的规则，不能存成“我的”策略的新一版；请另存为一条 AI 策略"

// errAIDraftSpecLegacy 是旧接口保存命中 AI 指纹时的提示。
const errAIDraftSpecLegacy = "这条规则是 AI 生成的，请在策略库保存（会记为 AI 来源）"

// legacySpecUnchanged 给旧接口 PUT /api/custom-strategies/{id} 用：库里这条已经是 AI 来源，或者提交的规则和库里的一样
// （只改名称、说明），返回 true，不再按 AI 指纹拦。新建（id 为 0）或读不到时返回 false。
func (s *Server) legacySpecUnchanged(ctx context.Context, id int64, fp string) bool {
	if id <= 0 {
		return false
	}
	it, _, _, err := s.findStrategy(ctx, registry.KeyPrefixCustom+strconv.FormatInt(id, 10))
	if err != nil || it.custom == nil {
		return false
	}
	return it.env.Source == registry.SourceAI || customSpecFingerprint(it.custom.Spec) == fp
}
