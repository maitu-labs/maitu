package pmarket

import (
	"context"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// 插件配置里的密钥（如同花顺 API Key）只存在 installed_plugin.config_json 里，不能出现在任何接口响应、错误信息、
// 审计记录和日志里。T3 实测：安装 / 升级接口的响应曾原样带回 installed.config（明文 Key）。
// 下面两个函数是统一出口：返回给前端的安装记录用 MaskRecord 打码，错误信息用 ScrubErr 抹掉密钥值。

// secretFields 返回插件配置项定义：优先用正在运行的插件清单；拿不到清单时把记录里的每一项都当密钥处理（宁可多抹）。
func secretFields(id string, cfg map[string]string) []plugin.Field {
	if p := ext.Get(id); p != nil {
		if fields := p.Manifest().Config; len(fields) > 0 {
			known := map[string]bool{}
			for _, f := range fields {
				known[f.Key] = true
			}
			for k := range cfg {
				if !known[k] { // 清单里没有的项（旧版本留下的）一律当密钥
					fields = append(fields, plugin.Field{Key: k, Secret: true})
				}
			}
			return fields
		}
	}
	fields := make([]plugin.Field, 0, len(cfg))
	for k := range cfg {
		fields = append(fields, plugin.Field{Key: k, Secret: true})
	}
	return fields
}

// MaskRecord 返回可以放进接口响应的安装记录：密钥项按 plugin.Mask 打码（与插件列表的 values 一致）。
func MaskRecord(rec store.InstalledPluginRecord) store.InstalledPluginRecord {
	out := rec
	out.Command = append([]string(nil), rec.Command...)
	if len(rec.Config) > 0 {
		out.Config = plugin.Mask(secretFields(rec.ID, rec.Config), rec.Config)
	}
	return out
}

// ScrubErr 抹掉错误信息里出现的、这个插件已保存配置中的密钥值（含 URL 编码形式）。没有记录或没有配置时原样返回。
func (m *Manager) ScrubErr(ctx context.Context, id string, err error) error {
	if err == nil || m == nil || m.store == nil {
		return err
	}
	rec, ok, lerr := m.store.GetInstalledPlugin(ctx, id)
	if lerr != nil || !ok || len(rec.Config) == 0 {
		return err
	}
	return plugin.Scrub(secretFields(id, rec.Config), rec.Config, err)
}
