package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"market-thermometer/internal/config"
)

// v4 P3：PATCH /api/config —— 设置页“改了就生效”（方案 7.10、决策 D5）。
//
// 请求体是 JSON Merge Patch（RFC 7396），字段名与 GET /api/config 返回的 config 对象一致，例如
// {"news":{"sources":["cls","wallstreetcn"]}}。只允许下面白名单里可热生效的叶子路径：
//   - 白名单之外的一律整体拒绝（400，一项都不写）：listen、allowedHosts、httpProxy（网络，显式保存且需重启），
//     ai.*（模型与密钥走 PUT /api/ai/config 显式保存），各 options（可能含密钥）、plugins、dbPath、
//     polymarket.book 与 polymarket.strategy.shadow（需重启）、realtime（只在启动时构建）、
//     news.push.dryRun（测试用）、三个 proxy 开关（是否走代理属于“网络”分组，显式保存）。
//   - null（RFC 7396 的“删除”）不支持：删除整棵子树会让 Normalize 回填默认值，连带抹掉同级未提交的设置。
//   - 数组整体替换（与 RFC 7396 一致），对象按键合并。
//
// 合并基底是库内未打掩码的旧配置（Clone 保留 AI 密钥与 news 已配置标记），合并后复用 PUT 的
// Normalize 校验、pinProtectedConfig 安全边界与 commitConfig 热生效，每次写一条 config.patch 审计。
// 模块开关（PUT /api/modules）与机器人通知（POST /api/notify/settings）继续用各自的接口。
var configPatchPaths = []string{
	"backfillStart",

	"news.enabled",
	"news.sources",
	"news.llmTags",
	"news.retention.defaultDays",
	"news.retention.importantDays",
	"news.retention.announcementDays",
	"news.push.enabled",
	"news.push.minImportance",
	"news.push.watchedMinImportance",
	"news.push.quietStart",
	"news.push.quietEnd",
	"news.notify.thresholds.*",
	"news.notify.mineBoost",
	"news.notify.perMinute",
	"news.notify.quietStart",
	"news.notify.quietEnd",

	"crypto.collect",
	"crypto.sources",
	"crypto.primary",
	"crypto.symbols",
	"crypto.history.*",
	"crypto.everyMin",
	"crypto.perp.enabled",
	"crypto.perp.venues",
	"crypto.perp.symbols",
	"crypto.perp.history.*",
	"crypto.perp.fundingDays",
	"crypto.perp.oiPeriod",
	"crypto.perp.oiDays",

	"polymarket.collect",
	"polymarket.source",
	"polymarket.series",
	"polymarket.historyDays",
	"polymarket.everyMin",
	"polymarket.strategy.minEdge",
	"polymarket.strategy.df",
}

// configPatchMatches 判断叶子路径是否匹配一条白名单；“*”匹配一个任意的 map 键。
func configPatchMatches(pattern string, path []string) bool {
	parts := strings.Split(pattern, ".")
	if len(parts) != len(path) {
		return false
	}
	for i, part := range parts {
		if part != "*" && part != path[i] {
			return false
		}
	}
	return true
}

func configPatchPathAllowed(path []string) bool {
	return slices.ContainsFunc(configPatchPaths, func(pattern string) bool { return configPatchMatches(pattern, path) })
}

// configPatchLeaves 展开 Merge Patch 的全部叶子路径（对象递归，数组与标量是叶子）并逐个对照白名单。
// 任一路径不允许、出现 null 或资讯通知阈值的分类键不认识时返回错误，调用方整体拒绝。
func configPatchLeaves(patch map[string]any) ([]string, error) {
	var leaves, denied []string
	var walk func(prefix []string, value any) error
	walk = func(prefix []string, value any) error {
		path := strings.Join(prefix, ".")
		switch v := value.(type) {
		case nil:
			return fmt.Errorf("不支持用 null 删除设置项：%s", path)
		case map[string]any:
			for key, child := range v {
				if key == "" {
					return errors.New("设置项名称不能为空")
				}
				if err := walk(append(slices.Clone(prefix), key), child); err != nil {
					return err
				}
			}
			return nil
		case []any:
			if slices.Contains(v, nil) {
				return fmt.Errorf("设置项 %s 的列表里不能有 null", path)
			}
		}
		if !configPatchPathAllowed(prefix) {
			denied = append(denied, path)
			return nil
		}
		if len(prefix) == 4 && prefix[1] == "notify" && prefix[2] == "thresholds" && !slices.Contains(config.NewsNotifyKeys, prefix[3]) {
			return fmt.Errorf("资讯通知阈值没有这个分类：%s", prefix[3])
		}
		leaves = append(leaves, path)
		return nil
	}
	if err := walk(nil, patch); err != nil {
		return nil, err
	}
	if len(denied) > 0 {
		slices.Sort(denied)
		return nil, fmt.Errorf("这些设置项不能即时修改：%s（网络、监听地址、AI 模型与密钥、插件与数据源参数须在对应分组显式保存）", strings.Join(denied, "、"))
	}
	if len(leaves) == 0 {
		return nil, errors.New("没有要修改的设置项")
	}
	slices.Sort(leaves)
	return leaves, nil
}

// configPatch 按 JSON Merge Patch 即时修改白名单内的设置项（方案 7.10）。
func (s *Server) configPatch(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	var patch map[string]any
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&patch); err != nil || patch == nil {
		writeErr(w, http.StatusBadRequest, "请求体须为 JSON 对象（JSON Merge Patch）")
		return
	}
	paths, err := configPatchLeaves(patch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	s.configSaveMu.Lock()
	defer s.configSaveMu.Unlock()
	prev, _, _, ok, err := s.store.LoadAppConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		if s.opt.Config != nil {
			prev = s.opt.Config.Clone()
		} else {
			prev = config.Default()
		}
	}
	// 只应用校验过的那份数据：原始 body 里的重复键（{"ai":{"baseUrl":…},"ai":{}}）在 map 里后者覆盖前者、
	// 能骗过白名单，在结构体里却会逐个写入；所以把校验后的 map 重新编码再写进配置，不再碰原始 body。
	validated, err := json.Marshal(patch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	next := prev.Clone()
	if err := json.Unmarshal(validated, next); err != nil {
		writeErr(w, http.StatusBadRequest, "设置值的类型不正确："+strings.Join(paths, "、"))
		return
	}
	// 基底来自完整配置，news 分区一定存在：保留“全部资讯源都关掉”的显式选择，不被 Normalize 回填默认源。
	next.MarkNewsConfigured()
	if err := next.Normalize(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	pinProtectedConfig(next, prev)
	// PATCH 不碰 AI 分区与代理：密钥按“空则保留库内已有”写、不重建 AI 客户端，避免读取密钥失败时误删。
	hotApplied, warnings, err := s.commitConfig(r.Context(), next, "config.patch", false)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	restartChanged := restartKeysChanged(prev, next)
	restartRequired := len(restartChanged) > 0
	s.audit(r.Context(), "config.patch", "app_config", map[string]any{
		"paths":           paths,
		"patch":           patch, // 白名单内没有密钥字段，可以原样记录，便于审计页白话化（“你关闭了资讯源 X”）
		"hotApplied":      hotApplied,
		"restartRequired": restartRequired,
		"restartKeys":     restartChanged,
		"reloadFailed":    len(warnings) > 0,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"changed":         paths,
		"config":          next.Masked(),
		"hotApplied":      hotApplied,
		"restartRequired": restartRequired,
		"restartKeys":     restartChanged,
		"warnings":        warnings,
	})
}
