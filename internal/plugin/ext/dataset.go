package ext

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// ---- 专题数据集 (dataset_source，协议 v2) ----
//
// 数据集名与行结构由宿主定义（ds.DatasetSchemas）：宿主不认识的数据集不调用也不展示，
// 行里多出来的字段丢弃，缺必填字段或类型不对时整页拒绝（ds.DatasetSchema.CleanRows）。
// “未获授权”（-32002）按数据集分别记录，一个数据集没授权不影响其他数据集。

const maxDatasetList = 200

type datasetSource struct {
	p *Process
}

func (s *datasetSource) Name() string { return s.p.manifest.Name }

// Disabled 实现 ds.Disabler：停用的插件（如同花顺）按没装处理（ds.EnabledDatasets 跳过它）。
func (s *datasetSource) Disabled() bool { return s.p.Disabled() }

func (s *datasetSource) Datasets(ctx context.Context) ([]ds.DatasetInfo, error) {
	var res struct {
		Datasets []ds.DatasetInfo `json:"datasets"`
	}
	if err := s.p.Call(ctx, "dataset.list", map[string]any{}, &res); err != nil {
		return nil, unwrapRPC(err)
	}
	if len(res.Datasets) > maxDatasetList {
		return nil, fmt.Errorf("插件 %s 声明了 %d 个数据集，超过上限 %d", s.Name(), len(res.Datasets), maxDatasetList)
	}
	out := make([]ds.DatasetInfo, 0, len(res.Datasets))
	seen := map[string]bool{}
	for _, d := range res.Datasets {
		if _, ok := ds.DatasetSchemaOf(d.ID); !ok || seen[d.ID] {
			continue // 宿主不认识的数据集不展示
		}
		seen[d.ID] = true
		switch d.History {
		case ds.DatasetHistoryDate, ds.DatasetHistoryRange:
		default:
			d.History = ds.DatasetHistoryNone
		}
		out = append(out, d)
	}
	return out, nil
}

type datasetWirePage struct {
	Rows       []map[string]json.RawMessage `json:"rows"`
	NextCursor string                       `json:"nextCursor"`
	AsOf       int64                        `json:"asOf"`
}

func (s *datasetSource) Fetch(ctx context.Context, req ds.DatasetRequest) (ds.DatasetPage, error) {
	schema, ok := ds.DatasetSchemaOf(req.Dataset)
	if !ok {
		return ds.DatasetPage{}, fmt.Errorf("宿主没有定义数据集 %q", truncate(req.Dataset, 60))
	}
	for _, d := range []string{req.Date, req.From, req.To} {
		if d != "" && !validDate(d) {
			return ds.DatasetPage{}, fmt.Errorf("日期 %q 格式应为 YYYY-MM-DD", truncate(d, 20))
		}
	}
	if req.From != "" && req.To != "" && req.From > req.To {
		return ds.DatasetPage{}, fmt.Errorf("日期区间 %s–%s 不合法", req.From, req.To)
	}
	var res datasetWirePage
	if err := s.p.callScoped(ctx, req.Dataset, "dataset.fetch", req, &res); err != nil {
		if code, ok := ErrorCode(err); ok && (code == CodeNotSupported || code == CodeMethodNotFound) {
			return ds.DatasetPage{}, ds.ErrNotSupported
		}
		return ds.DatasetPage{}, unwrapRPC(err)
	}
	rows, err := schema.CleanRows(res.Rows)
	if err != nil {
		return ds.DatasetPage{}, fmt.Errorf("插件 %s 返回的数据不合法：%w", s.Name(), err)
	}
	return ds.DatasetPage{Rows: rows, NextCursor: truncate(strings.TrimSpace(res.NextCursor), 500), AsOf: max(res.AsOf, 0)}, nil
}
