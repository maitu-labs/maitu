// 源码链接（v9 L11）：本项目按 AGPL-3.0 发布，第 13 条要求向经网络使用本程序的人提供正在运行的这份源码。
// 改了代码并对外提供服务的人，把 SOURCE_REPO 换成自己公开源码的仓库地址即可，界面上只有这一处引用。
export const SOURCE_REPO = 'https://github.com/maitu-labs/maitu'

/** 正在运行的版本对应的源码：构建时注入了提交号就指到那个提交，本地编译（commit 为 none）指到仓库首页。 */
export function sourceHref(commit?: string | null): string {
  return /^[0-9a-f]{7,40}$/i.test(commit ?? '') ? `${SOURCE_REPO}/tree/${commit}` : SOURCE_REPO
}
