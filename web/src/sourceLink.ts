// 源码链接（v9 L11）：本项目按 AGPL-3.0 发布，第 13 条要求向经网络使用本程序的人提供正在运行的这份源码。
// 改了代码并对外提供服务的人，把 SOURCE_REPO 换成自己公开源码的仓库地址即可，“源码”和“反馈问题”两个链接都由它得出。
export const SOURCE_REPO = 'https://github.com/maitu-labs/maitu'

/** 正在运行的版本对应的源码：构建时注入了提交号就指到那个提交，本地编译（commit 为 none）指到仓库首页。 */
export function sourceHref(commit?: string | null): string {
  return /^[0-9a-f]{7,40}$/i.test(commit ?? '') ? `${SOURCE_REPO}/tree/${commit}` : SOURCE_REPO
}

/** 忘了登录口令：README 常见问题里有按安装方式写的重设步骤。 */
export const FORGOT_PASSWORD_HREF = `${SOURCE_REPO}#常见问题`

/** 版本号的显示文字，例如“v1.0.0 · abc1234”；没有注入提交号时只有版本号。 */
export function versionText(version: string, commit?: string | null): string {
  return commit && commit !== 'none' ? `${version} · ${commit.slice(0, 7)}` : version
}

/**
 * “反馈问题”：打开 GitHub 的新建 issue 页，选好问题模板并填好版本一栏（version 是 .github/ISSUE_TEMPLATE/bug.yml 里的字段 id）。
 * 只带这两项。不要加当前页面、地址、设置或持仓等内容：issue 是公开的，这些由用户自己决定写不写。
 */
export function feedbackHref(version: string, commit?: string | null): string {
  return `${SOURCE_REPO}/issues/new?${new URLSearchParams({ template: 'bug.yml', version: versionText(version, commit) })}`
}
