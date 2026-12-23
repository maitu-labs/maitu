package pmarket

// 官方插件源与内置信任公钥。
//
// 官方源索引 registry.json 必须带 minisign（Ed25519）签名 registry.json.minisig，并由下面任一把公钥签出；
// 最多同时内置 2 把（当前 + 下一把），换钥时先发一版同时含新旧两把的主程序，再让插件仓库改用新私钥。
// 公钥不是机密，直接写在代码里；私钥只在插件仓库的 Actions Secret 里，没有备份。

// OfficialSourceID 是内置官方插件源在 plugin_source 表里的固定 ID（不可删除）。
const OfficialSourceID = "official"

// OfficialSourceName 是官方源在插件页上的显示名。
const OfficialSourceName = "官方插件源"

// OfficialRegistryURL 是官方插件源索引地址（插件仓库 GitHub Pages）。
const OfficialRegistryURL = "https://maitu-labs.github.io/maitu-plugins/registry.json"

// officialPublicKeys 是官方源的信任公钥（minisign 公钥的 base64 行）。
//
// 当前这把是官方插件源（插件仓库 maitu-plugins）正在使用的签名公钥，密钥 ID FE15898B30F1F254。
//   - 私钥只在插件仓库的 Actions Secret 里，没有备份。丢失或泄露时重新生成一对：
//     主程序先发一个同时认新旧两把公钥的版本，插件仓库再改用新私钥签名。
//   - 签名只能证明索引来自官方插件仓库、没有被改过。信不信任这个来源、装不装插件，由用户自己决定。
//
// 单测使用 testdata/minisign 下由 minisign 命令行签出的另一套测试样本，不依赖这里的取值。
var officialPublicKeys = []string{
	"RWRU8vEwi4kV/nv3KHPgycCFhKl6B5JT13C7SW2zj2IdZKX7KLTKm6/6", // 密钥 ID FE15898B30F1F254
}

// OfficialPublicKeys 解析内置的官方公钥；解析失败的条目会被跳过（由单测保证内置值都合法）。
func OfficialPublicKeys() []MinisignPublicKey {
	out := make([]MinisignPublicKey, 0, len(officialPublicKeys))
	for _, s := range officialPublicKeys {
		if k, err := ParseMinisignPublicKey(s); err == nil {
			out = append(out, k)
		}
	}
	return out
}
