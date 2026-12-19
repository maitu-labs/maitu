package job

import (
	"context"
	"fmt"

	"market-thermometer/internal/backtest"
)

// v6-W4a：策略体检的取数薄包装（只读本地数据，不触发补数）。体检要在同一份行情上反复跑约 26 次回测，
// 所以先一次性加载，再交给 backtest.CheckCustom / CheckRotation 在内存里计算。

// CustomCheckPoints 加载条件择时策略的行情点（与回测同一套口径），返回补齐默认值后的 spec。
func (r *Runner) CustomCheckPoints(ctx context.Context, spec backtest.CustomSpec) ([]backtest.CustomSeriesPoint, backtest.CustomSpec, error) {
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		return nil, spec, err
	}
	if spec.Plugin != "" || spec.Rotation != nil {
		return nil, spec, fmt.Errorf("体检只适用于可视化规则策略")
	}
	return r.customBacktestPoints(ctx, spec, false)
}

// RotationCheckUniverse 加载轮动策略的标的池行情。
func (r *Runner) RotationCheckUniverse(ctx context.Context, spec backtest.RotationSpec) (map[string][]backtest.CustomSeriesPoint, error) {
	if err := backtest.ValidateRotationSpec(&spec); err != nil {
		return nil, err
	}
	return r.rotationUniverse(ctx, spec, false)
}
