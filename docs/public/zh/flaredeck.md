---
title: 构建与运行
description: 从源码构建桌面和手机上的 Flaredeck，并用示例数据体验。
group: Flaredeck
order: 4
---

需要 [Go](https://go.dev/dl/) 1.27.5 或更高版本，NSGo 的工具随存储库提供。

```sh
git clone https://github.com/nsgo-dev/nsgo-cloudflare
cd nsgo-cloudflare/apps/flaredeck
go tool nsgo dev
```

`dev` 会为当前电脑构建 Flaredeck 并打开它。macOS 和 iOS 需要 Xcode，Linux 需要 GTK 4 和另外几个库，见 [NSGo 的环境要求](https://nsgo.dev/zh/docs/getting-started/#环境要求)。

## 没有账户也能体验

在登录页点击**用示例数据体验**，会打开一个只存在于内存里的虚构账户：每项服务都有数据，改动会保留到你退出为止，什么都不会发给 Cloudflare。点击**设置 > 退出演示**返回。

## 构建安装包

在 `apps/flaredeck` 里运行：

```sh
go tool nsgo build                      # nsgo.yaml 里的所有目标
go tool nsgo build -target macos_arm64  # 只构建其中一个
```

安装包放在 `dist/releases`。macOS 和 iOS 的安装包需要在装有 Xcode 的 Mac 上构建，所以在其他电脑上请指定要构建的目标。

| 系统 | 目标 |
| --- | --- |
| macOS | `macos_arm64`、`macos_x64` |
| Windows | `windows_x64`、`windows_arm64` |
| Linux | `linux_x64`、`linux_arm64` |
| 手机和平板 | `ios`、`android` |

- 存储库没有指定签名文件，要把安装包分发给别人，先配置自己的签名，见[签名](https://nsgo.dev/zh/docs/building/signing/)。
- Android 应用目前无法运行（[限制](limits.md#android)）。

## 键盘快捷键

菜单里也有这些操作。平板和手机接上键盘后同样可以使用快捷键。

| 用途 | macOS、iPadOS | 其他系统 |
| --- | --- | --- |
| 前往服务、网站或项目 | ⌘K | Ctrl+K |
| 刷新当前页面 | ⌘R | Ctrl+R |
| 跳到页面的筛选框 | ⌘F | Ctrl+F |
| 新建，例如 DNS 记录或 Worker | ⌘N | Ctrl+N |
| 打开另一个窗口 | | Ctrl+Shift+N |
| 返回上一页 | ⌘[ | Alt+← |
| 打开前九项服务之一 | ⌘1–⌘9 | Ctrl+1–Ctrl+9 |
| 打开设置 | ⌘, | Ctrl+, |

当前页面没有的操作在菜单里是灰色的。**前往**菜单列出所有服务。

## 查找

账户旁的放大镜或 ⌘K 会打开**前往**，可以按名称或 ID 查找服务、网站及其页面、Workers、Pages 项目、R2 存储桶、D1 数据库、KV 命名空间、队列和隧道。每个账户的这些列表只在第一次打开时请求一次。其他服务的项目在你打开过那项服务之后也能找到。

粘贴 Cloudflare 控制台的地址，就会在 Flaredeck 中打开同一页面。

## 固定和最近打开

页面菜单里的**固定**会把 Worker、存储桶、网站的页面等项目放到侧边栏顶部，**取消固定**会把它移走。下面是最近打开的三个项目。在**前往**里输入之前，会先列出已固定的和最近打开的八个项目。

每个登录和账户各有一份。Flaredeck 把它们的名称和 ID 存在本机，退出登录时删除。已在 Cloudflare 删除的项目，打开一次后就会从这里消失。

## 链接

页面菜单里的**复制链接**会复制指向该服务或项目的 `flaredeck://` 链接，可以放进笔记或运维手册。打开链接只会显示对应的页面，不会更改任何内容。当前登录能访问链接所属的账户时，Flaredeck 会切换过去；还没登录或已锁定时，会等你登录或解锁后再打开；有内容没保存时会先询问。

在桌面上，**前往 > 打开已复制的链接**还接受 Cloudflare 控制台的地址，例如 `https://dash.cloudflare.com/<account>/example.com/dns/records`，并在 Flaredeck 里显示同一页面。直接点击 `dash.cloudflare.com` 的地址仍会在浏览器中打开。

下次启动会回到你离开的位置，包括当时打开的项目。

在触摸屏上下拉页面即可刷新。离开 Flaredeck 三分钟以上再回来时，当前页面会自动重新读取，停留的位置不变。有对话框打开、选中了行或有未保存的内容时，会等到这些结束后再读取。

## 多个窗口

在 Windows 和 Linux 上，**文件 > 新建窗口**会用同一个登录再打开一个窗口，从原来那个窗口的页面开始。Mac 上只有一个窗口。之后每个窗口各看各的，可以并排查看两个账户或两项服务。关闭窗口时，如果里面有未保存的内容，会先询问。退出登录和切换登录对所有窗口都有效。

## 设置

**设置**在侧边栏下方和登录页上，macOS 上也在 Flaredeck 菜单里。

- **外观**：**跟随系统**、**浅色**或**深色**，桌面上也可以用菜单**显示 > 外观**切换。
- **语言**：跟随系统、英文或简体中文。
- **启动时打开**：Flaredeck 启动后显示的服务，或者上次离开的页面。手机上如果没有在这里选择服务，启动后显示服务列表。
- **离开时锁定**：Flaredeck 启动时，以及你离开这么久之后，会[确认你的身份](signing-in.md#锁定-flaredeck)。
- **登录**：切换到另一个登录、添加登录，或者[退出登录](signing-in.md#保存多个登录)。
- **侧边栏**：显示哪些服务，以及它们的顺序。快捷键 ⌘1–⌘9 和**前往**菜单都跟随这个设置。
- **网络**：[代理](#使用代理)。
- **帮助**：这些使用指南、报告问题的地方，以及可以复制到报告里的版本和系统信息。桌面上也可以用**帮助**菜单。

### 使用代理

**设置 > 网络 > 代理**在登录之前也可以设置。

- **环境变量**是默认值，使用 `HTTPS_PROXY` 和 `NO_PROXY` 指定的代理。从程序坞或“开始”菜单打开的应用通常没有这两个变量。
- **指定地址**使用你填写的代理，地址以 `http://`、`https://` 或 `socks5://` 开头，需要时再填写用户名和密码。**检查并保存**会通过它向 Cloudflare 查询公开的 IP 段，不会带上你的凭据，成功后才保存地址。用户名和密码保存在系统的钥匙串里。
- **不使用**会直接连接 Cloudflare，不管环境变量怎么设置。

Flaredeck 不会读取系统网络设置里的代理。

## Cloudflare 出现故障时

Cloudflare 处理故障期间，窗口顶部会显示故障的名称，以及[状态页](https://www.cloudflarestatus.com)的链接。关闭之后，出现新的故障时才会再次显示。Flaredeck 在前台时每五分钟查询一次状态页，不会带上你的凭据。

接下来[登录](signing-in.md)自己的账户。
