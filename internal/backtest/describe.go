package backtest

// DescribeRule 把一条买卖条件积木写成白话（如“收盘价 > MA200”），与回测买卖点标注同一份文字。
// v6 策略注册表的 summary 与 AI 草稿的白话说明都复用它，不各写一套。
func DescribeRule(r CustomRule) string { return describeRule(r) }
