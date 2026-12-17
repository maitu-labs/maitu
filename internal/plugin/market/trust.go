package pmarket

// 官方插件源与内置信任公钥。
//
// 官方源索引 registry.json 必须带 minisign（Ed25519）签名 registry.json.minisig，并由下面任一把公钥签出；
// 最多同时内置 2 把（当前 + 下一把），换钥时先发一版同时含新旧两把的主程序，再让插件仓库改用新私钥。
// 公钥不是机密，直接写在代码里；私钥只在插件仓库的 GitHub Secrets 和主人的离线备份里。

// OfficialSourceID 是内置官方插件源在 plugin_source 表里的固定 ID（不可删除）。
const OfficialSourceID = "official"

// OfficialSourceName 是官方源在插件页上的显示名。
const OfficialSourceName = "官方插件源"

// OfficialRegistryURL 是官方插件源索引地址（插件仓库 GitHub Pages）。
const OfficialRegistryURL = "https://mistquay.github.io/market-thermometer-plugins/registry.json"

// officialPublicKeys 是官方源的信任公钥（minisign 公钥的 base64 行）。
//
// 注意：当前这把是插件仓库 market-thermometer-plugins 的**测试密钥**（minisign -G -E 生成，keyID FE15898B30F1F254），
// 只用于联调，以后由主人更换为正式密钥（可先把正式公钥加为第二把，插件仓库切到正式私钥后再删掉测试公钥）。
// 单测使用 testdata/minisign 下由 minisign 命令行签出的另一套测试样本，不依赖这里的取值。
var officialPublicKeys = []string{
	"RWRU8vEwi4kV/nv3KHPgycCFhKl6B5JT13C7SW2zj2IdZKX7KLTKm6/6", // 测试密钥 FE15898B30F1F254，待主人更换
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
