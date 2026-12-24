package job

// ForceComputeGate 让多因子计算和因子研究共用一个名额，像小内存容器里那样；返回恢复函数。只给测试用（其他包的测试碰不到名额）。
func ForceComputeGate() (restore func()) {
	prev := heavyGate
	heavyGate = factorGate
	return func() { heavyGate = prev }
}
