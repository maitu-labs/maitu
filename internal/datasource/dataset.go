package datasource

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// DatasetSource 是专题数据集源（插件协议 v2 的 dataset_source，如同花顺的涨停池、异动原因、概念板块）的宿主侧接口。
// 数据集的名字与行结构由宿主定义（见 DatasetSchemas），插件只能按宿主的结构返回行，不能自造表或字段：
// 不认识的数据集直接拒绝，行里多出来的字段丢弃，类型不对或缺必填字段整批拒绝。
type DatasetSource interface {
	Name() string
	// Datasets 返回插件声明支持、且宿主认识的数据集。
	Datasets(ctx context.Context) ([]DatasetInfo, error)
	// Fetch 拉取一页数据；返回的行已按宿主 schema 校验、清洗。
	Fetch(ctx context.Context, req DatasetRequest) (DatasetPage, error)
}

// 数据集的历史可查范围。
const (
	DatasetHistoryNone  = "none"  // 只有当前值
	DatasetHistoryDate  = "date"  // 可按单个交易日查历史
	DatasetHistoryRange = "range" // 可按日期区间查
)

// DatasetInfo 是 dataset.list 的一条。
type DatasetInfo struct {
	ID      string `json:"id"`
	History string `json:"history,omitempty"` // none | date | range，缺省 none
}

// DatasetRequest 是 dataset.fetch 的参数。Date / From / To 为北京日期（A 股数据集）或数据集定义的当地日期。
type DatasetRequest struct {
	Dataset string            `json:"dataset"`
	Date    string            `json:"date,omitempty"`
	From    string            `json:"from,omitempty"`
	To      string            `json:"to,omitempty"`
	Cursor  string            `json:"cursor,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
}

// DatasetRow 是按宿主 schema 清洗后的一行：键只会是 schema 里的字段名；
// 值的类型：string / date / time / code6 → string，number → float64，int → int64，bool → bool，缺失为不存在。
type DatasetRow map[string]any

// DatasetPage 是 dataset.fetch 的一页结果。
type DatasetPage struct {
	Rows       []DatasetRow `json:"rows"`
	NextCursor string       `json:"nextCursor,omitempty"`
	AsOf       int64        `json:"asOf,omitempty"` // 数据时间，Unix 毫秒
}

// 字段类型。
const (
	FieldString = "string"
	FieldNumber = "number"
	FieldInt    = "int"
	FieldBool   = "bool"
	FieldDate   = "date"  // YYYY-MM-DD
	FieldTime   = "time"  // HH:MM 或 HH:MM:SS
	FieldCode6  = "code6" // A 股 6 位代码
)

// DatasetField 是数据集的一列。MaxLen 只对字符串类有效（按字符数截断，0 为 200）。
type DatasetField struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"`
	MaxLen   int    `json:"maxLen,omitempty"`
	Label    string `json:"label,omitempty"`
}

// DatasetSchema 是宿主定义的一个数据集。
type DatasetSchema struct {
	ID      string         `json:"id"`
	Label   string         `json:"label"`
	Market  string         `json:"market"`
	MaxRows int            `json:"maxRows"` // 单页最多行数
	Fields  []DatasetField `json:"fields"`
}

// 宿主定义的数据集（T2 落地时按需追加字段；只追加可选字段才向后兼容）。
var datasetSchemas = map[string]DatasetSchema{}

func init() {
	limitPool := func(id, label string) DatasetSchema {
		return DatasetSchema{ID: id, Label: label, Market: "CN", MaxRows: 2000, Fields: []DatasetField{
			{Name: "date", Type: FieldDate, Required: true, Label: "交易日"},
			{Name: "code", Type: FieldCode6, Required: true, Label: "代码"},
			{Name: "name", Type: FieldString, MaxLen: 40, Label: "名称"},
			{Name: "reason", Type: FieldString, MaxLen: 500, Label: "原因"},
			{Name: "firstTime", Type: FieldTime, Label: "首次封板时间"},
			{Name: "lastTime", Type: FieldTime, Label: "最后封板时间"},
			{Name: "sealAmount", Type: FieldNumber, Label: "封单额（元）"},
			{Name: "boardText", Type: FieldString, MaxLen: 20, Label: "几天几板"},
			{Name: "boardCount", Type: FieldInt, Label: "连板数"},
			{Name: "openCount", Type: FieldInt, Label: "开板次数"},
			{Name: "changePct", Type: FieldNumber, Label: "涨跌幅（%）"},
			{Name: "price", Type: FieldNumber, Label: "最新价"},
			{Name: "amount", Type: FieldNumber, Label: "成交额（元）"},
			{Name: "turnover", Type: FieldNumber, Label: "换手率（%）"},
			{Name: "floatMv", Type: FieldNumber, Label: "流通市值（元）"},
		}}
	}
	for _, s := range []DatasetSchema{
		limitPool("cn.limit_up_pool", "涨停池"),
		limitPool("cn.limit_down_pool", "跌停池"),
		limitPool("cn.limit_break_pool", "炸板池"),
		{ID: "cn.limit_ladder", Label: "连板天梯", Market: "CN", MaxRows: 2000, Fields: []DatasetField{
			{Name: "date", Type: FieldDate, Required: true, Label: "交易日"},
			{Name: "boardCount", Type: FieldInt, Required: true, Label: "连板数"},
			{Name: "code", Type: FieldCode6, Required: true, Label: "代码"},
			{Name: "name", Type: FieldString, MaxLen: 40, Label: "名称"},
			{Name: "reason", Type: FieldString, MaxLen: 500, Label: "原因"},
		}},
		{ID: "cn.limit_stats", Label: "涨停强度与晋级统计", Market: "CN", MaxRows: 400, Fields: []DatasetField{
			{Name: "date", Type: FieldDate, Required: true, Label: "交易日"},
			{Name: "limitUp", Type: FieldInt, Label: "涨停数"},
			{Name: "limitDown", Type: FieldInt, Label: "跌停数"},
			{Name: "limitBreak", Type: FieldInt, Label: "炸板数"},
			{Name: "sealRate", Type: FieldNumber, Label: "封板率（0–1）"},
			{Name: "promotionRate", Type: FieldNumber, Label: "连板晋级率（0–1）"},
			{Name: "maxBoard", Type: FieldInt, Label: "最高连板"},
		}},
		{ID: "cn.anomaly_reason", Label: "异动原因", Market: "CN", MaxRows: 5000, Fields: []DatasetField{
			{Name: "date", Type: FieldDate, Required: true, Label: "交易日"},
			{Name: "code", Type: FieldCode6, Required: true, Label: "代码"},
			{Name: "name", Type: FieldString, MaxLen: 40, Label: "名称"},
			{Name: "time", Type: FieldTime, Label: "异动时间"},
			{Name: "tag", Type: FieldString, MaxLen: 40, Label: "异动类型"},
			{Name: "reason", Type: FieldString, Required: true, MaxLen: 2000, Label: "原因"},
		}},
		{ID: "cn.board_list", Label: "板块列表", Market: "CN", MaxRows: 5000, Fields: []DatasetField{
			{Name: "boardId", Type: FieldString, Required: true, MaxLen: 40, Label: "板块代码"},
			{Name: "name", Type: FieldString, Required: true, MaxLen: 60, Label: "板块名称"},
			{Name: "category", Type: FieldString, MaxLen: 20, Label: "类别（concept / industry / region / style）"},
		}},
		{ID: "cn.board_members", Label: "板块成分", Market: "CN", MaxRows: 20000, Fields: []DatasetField{
			{Name: "boardId", Type: FieldString, Required: true, MaxLen: 40, Label: "板块代码"},
			{Name: "code", Type: FieldCode6, Required: true, Label: "代码"},
			{Name: "name", Type: FieldString, MaxLen: 40, Label: "名称"},
		}},
	} {
		datasetSchemas[s.ID] = s
	}
}

// DatasetSchemaOf 返回宿主定义的数据集 schema。
func DatasetSchemaOf(id string) (DatasetSchema, bool) {
	s, ok := datasetSchemas[id]
	return s, ok
}

// DatasetSchemas 返回全部宿主定义的数据集（按 ID 排序）。
func DatasetSchemas() []DatasetSchema {
	out := make([]DatasetSchema, 0, len(datasetSchemas))
	for _, s := range datasetSchemas {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

var (
	code6RE = regexp.MustCompile(`^[0-9]{6}$`)
	timeRE  = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9](:[0-5][0-9])?$`)
)

// CleanRows 按 schema 校验并清洗插件返回的行（不可信输入）：多出的字段丢弃，字符串按 MaxLen 截断，
// 数值必须有限，缺必填字段或类型不对时整批拒绝并指出第几行。
func (s DatasetSchema) CleanRows(raw []map[string]json.RawMessage) ([]DatasetRow, error) {
	if len(raw) > s.MaxRows {
		return nil, fmt.Errorf("数据集 %s 单页 %d 行，超过上限 %d", s.ID, len(raw), s.MaxRows)
	}
	out := make([]DatasetRow, 0, len(raw))
	for i, in := range raw {
		row := DatasetRow{}
		for _, f := range s.Fields {
			v, ok := in[f.Name]
			if !ok || string(v) == "null" {
				if f.Required {
					return nil, fmt.Errorf("数据集 %s 第 %d 行缺少必填字段 %s", s.ID, i+1, f.Name)
				}
				continue
			}
			val, err := f.clean(v)
			if err != nil {
				return nil, fmt.Errorf("数据集 %s 第 %d 行字段 %s：%w", s.ID, i+1, f.Name, err)
			}
			row[f.Name] = val
		}
		out = append(out, row)
	}
	return out, nil
}

func (f DatasetField) clean(v json.RawMessage) (any, error) {
	switch f.Type {
	case FieldNumber:
		var n float64
		if err := json.Unmarshal(v, &n); err != nil {
			return nil, fmt.Errorf("应为数值")
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, fmt.Errorf("不是有限数")
		}
		return n, nil
	case FieldInt:
		var n float64
		if err := json.Unmarshal(v, &n); err != nil || n != math.Trunc(n) || math.Abs(n) > 1<<53 {
			return nil, fmt.Errorf("应为整数")
		}
		return int64(n), nil
	case FieldBool:
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			return nil, fmt.Errorf("应为布尔值")
		}
		return b, nil
	}
	var str string
	if err := json.Unmarshal(v, &str); err != nil {
		return nil, fmt.Errorf("应为字符串")
	}
	str = strings.TrimSpace(str)
	switch f.Type {
	case FieldDate:
		if _, err := time.Parse(time.DateOnly, str); err != nil {
			return nil, fmt.Errorf("日期 %q 格式应为 YYYY-MM-DD", clip(str, 20))
		}
	case FieldTime:
		if !timeRE.MatchString(str) {
			return nil, fmt.Errorf("时间 %q 格式应为 HH:MM 或 HH:MM:SS", clip(str, 20))
		}
	case FieldCode6:
		if !code6RE.MatchString(str) {
			return nil, fmt.Errorf("代码 %q 应为 6 位数字", clip(str, 20))
		}
	case FieldString:
		n := f.MaxLen
		if n <= 0 {
			n = 200
		}
		str = clip(strings.Map(dropControl, str), n)
	default:
		return nil, fmt.Errorf("未知字段类型 %q", f.Type)
	}
	return str, nil
}

func dropControl(r rune) rune {
	if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f {
		return -1
	}
	return r
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

type DatasetFactory func(env Env) (DatasetSource, error)

var (
	datasetMu  sync.RWMutex
	datasetReg = map[string]DatasetFactory{}
)

func UpsertDataset(name string, f DatasetFactory) {
	datasetMu.Lock()
	defer datasetMu.Unlock()
	datasetReg[name] = f
}

func UnregisterDataset(name string) {
	datasetMu.Lock()
	defer datasetMu.Unlock()
	delete(datasetReg, name)
}

// RegisteredDatasets 返回已挂载的 dataset_source 名称（排序后）。
func RegisteredDatasets() []string {
	datasetMu.RLock()
	defer datasetMu.RUnlock()
	out := make([]string, 0, len(datasetReg))
	for k := range datasetReg {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BuildDataset 按名称构造 dataset_source。
func BuildDataset(name string, env Env) (DatasetSource, error) {
	datasetMu.RLock()
	f, ok := datasetReg[name]
	datasetMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("datasource: unknown dataset source %q", name)
	}
	return f(env)
}
