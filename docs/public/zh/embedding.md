---
title: 嵌入界面
description: 在自己的 NSGo 应用里显示一项 Cloudflare 服务或整个控制台，并加上自己的页面。
group: Go 包
order: 6
---

`View` 是一个 `core.Node`，会填满容纳它的空间。给它一个会话和一个 ID 即可：

```go
package main

import (
	"os"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() { nsgo.Run(App, nsgo.WindowSize(900, 640)) }

// App opens the window.
func App(app *core.Scope) {
	s := session.New(session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}, session.Config{})
	nsgo.SetMainView(app, func(*core.Scope) core.Node {
		return dns.View{Session: s, ZoneID: os.Getenv("ZONE_ID"), ZoneName: "example.com"}
	})
}
```

[`examples/embed`](../../../examples/embed/main.go) 是带有控制台的完整应用，没有令牌时显示示例数据。[`examples/service`](../../../examples/service/main.go) 在控制台里加入了自己的服务，包括客户端、界面和它们的测试。

## 添加模块

在使用 Go 1.27.5 或更高版本的 [NSGo 应用](https://nsgo.dev/zh/docs/getting-started/)里运行：

```sh
go get github.com/nsgo-dev/nsgo-cloudflare
```

在正式发布之前，这还会把 `go.mod` 里的 NSGo 换成本模块所依赖的每日构建版。`nsgo add` 会拒绝这样的改动，所以请用 `go get`。

## 显示一项服务

账户的界面需要 `Session` 和 `AccountID`。网站的界面需要 `Session`、`ZoneID` 和 `ZoneName`，其中 `email.View` 和 `loadbalancing.View` 还需要 `AccountID`。两类各有哪些包见[服务](services.md)，ID 从哪里来见[查找 ID](clients.md#查找-id)。

有些界面还有别的字段：

| 字段 | 界面 | 用途 |
| --- | --- | --- |
| `Back` | 全部 | 在第一页的标题前放一个返回按钮，供你把界面作为自己导航里的一页时使用 |
| `AccountID` | `dns`、`rules`、`firewall`、`waitingrooms`、`customhostnames`、`zaraz`、网站的 `logpush`；`zones` 的 `Caching`、`SSL`、`Speed`、`SpeedTests`、`HealthChecks` 和 `Crawlers` | 让**在 Cloudflare 控制台打开**直接进入该账户，不再询问。`rules` 的跟踪请求需要它 |
| `Free` | `dns`；`zones` 的 `HealthChecks` 和 `Crawlers` | 隐藏免费计划的网站没有的内容，例如 DNS 记录的标签 |
| `Scan` | `dns` | 在记录列表之上直接打开扫描，查找域名在当前 DNS 提供商处的记录 |
| `Item` | 列表里的项目有自己页面的全部服务，即除 `home`、`account`、`audit`、`billing` 和单个网站的视图以外 | 在列表之上直接打开这个 ID 或名称的项目。有管辖区或命名空间时写在前面，例如 `r2` 的 `eu/backups`，具体见各个包的说明。项目已不存在时会提示，并留在列表 |
| `Open` | `home` | 打开一行所指的内容，参数是服务的 ID 和该服务的 `Item`。控制台会自己设置它 |
| `Page` | `zones` | 在网站 `Item` 的概览之上直接打开这个 ID 的页面 |
| `Pages` | `zones.View`、`zones.ZoneView` | 网站在概览之外能打开的页面，为 nil 时用 `zones.Pages()` |

[可以运行的示例](../../../services/r2/example_test.go)用 `Item` 和 `Back` 把一个存储桶作为应用里的一页。

`zones.Pages()` 有 DNS、缓存、SSL/TLS、安全、速度、速度测试、健康检查和 AI 爬虫。其他页面（例如 `email`、`rules`、`firewall`、`loadbalancing`、`customhostnames`、`zaraz`、`waitingrooms`、`logpush` 或自己的页面）用 `zones.Page` 追加；控制台已经带有这些，也可以[加上你自己的](#给每个网站添加页面)。

## 显示控制台

`console.View` 的侧边栏里有账户切换器和所有服务，切换器旁的信息按钮会显示账户 ID 和当前的登录凭据。窗口窄于 720 点时一次只显示一栏：

```go
console.View{Session: s}
```

| 字段 | 用途 |
| --- | --- |
| `Services` | 侧边栏列出的服务，为 nil 时用 `console.Services()` |
| `Selected`、`Account` | 保存所选服务和账户 ID 的信号，供应用在下次打开时回到原处 |
| `Place` | 保存用户所在位置的信号：服务、其中打开的项目，以及网站的页面。写入它就会直接跳转到那里，不会询问；需要询问时先用 [`Leaver`](#关闭前先询问) |
| `Link` | 用应用自己的 URL scheme 给出某个账户中某处的地址。设置后，页面的菜单里会有**复制链接** |
| `Marks` | 保存用户固定和最近打开的项目的 `console.Keeper`。设置后，菜单里会有**固定**，侧边栏和查找对话框会显示这两类项目 |
| `ServicesFunc` | 以函数给出服务，供用户可以随时隐藏服务或调整顺序的应用使用 |
| `Opened` | 手机上先显示所选的服务，而不是侧边栏 |
| `Footer` | 侧边栏下方的节点，例如设置按钮 |
| `Back` | 离开控制台：账户前会有返回按钮，系统的返回操作也会触发它。有内容没保存时，控制台会先询问 |

`console.Services()` 返回的切片归你所有，可以按 `ID` 筛选，也可以往后追加。传给它的页面会成为[每个网站的页面](#给每个网站添加页面)。

`console.ParseDashboardURL` 把 Cloudflare 控制台的地址转换为 `Place` 和它所属的账户，供接受用户粘贴地址的应用使用。

### 保存固定的项目

`console.Keeper` 负责读写一个账户的 `Marks`，也就是固定的和最近打开的项目的名称和 ID。在 `Marks` 方法里读取信号，控制台就会跟随它更新。下面的实现把它们存进应用的存储：

```go
type pins struct {
	stored *core.Persisted[map[string]console.Marks]
}

func (p pins) Marks(account string) console.Marks { return p.stored.Get()[account] }

func (p pins) Keep(account string, m console.Marks) {
	all := maps.Clone(p.stored.GetUntracked())
	all[account] = m
	_ = p.stored.Set(all)
}

keeper := pins{core.NewPersisted(cx, "pins", map[string]console.Marks{}, core.PersistOptions{})}
console.View{Session: s, Marks: keeper}
```

用户退出登录时，对存储的值调用 `Reset`。

## 关闭前先询问

界面里可能有没保存的文字，或者正在传输的文件。应用在退出登录、关闭页面或退出之前，可以让 `console.Leaver` 先询问。控制台和单项服务的界面都适用：

```go
func page(cx *core.Scope, s *session.Session, signOut func()) core.Node {
	leaver := console.NewLeaver(cx)
	return core.VStack(ui.FillRest, leaver,
		ui.Button{Text: "Sign out", OnPress: func() { leaver.Ask(signOut) }},
		console.View{Session: s})
}
```

`Unsaved` 返回当前是否有内容会丢失，供应用用自己的方式询问。`View.Back` 执行时，控制台已经询问过了。

## 添加自己的页面

```go
func onCall() console.Service {
	word := func(s string) func(*core.Scope) string { return func(*core.Scope) string { return s } }
	return console.Service{
		ID: "oncall", Section: word("My company"), Title: word("On call"), Icon: lucide.Phone,
		View: func(_ *session.Session, account session.Account) core.Node {
			return console.Page{Title: "On call", Body: core.Text{Content: account.Name}}
		},
	}
}

func myConsole(s *session.Session) core.Node {
	return console.View{Session: s, Services: append(console.Services(), onCall())}
}
```

- `console.Page` 会画出标题栏，窄窗口里它的返回按钮通往侧边栏。如果标题栏由你自己画，用 `console.Back` 取得同样的返回方式。
- 有了 `console.Hold(cx, lost)`，在 `lost` 返回 true 时（例如文字还没保存），控制台会先询问再离开页面。
- `Permissions` 是你的页面需要的令牌权限，例如 `{Key: "stream", Type: "edit"}`，[登录页](#获取凭据)会为它申请。
- `Section` 和 `Title` 是函数，因此可以跟随语言变化。同一分组的服务要在切片里相邻，才会排在一起。
- [`examples/service`](../../../examples/service/view.go) 的页面会加载要显示的内容，失败后可以重试。[两个可以运行的示例](../../../console/example_test.go)分别加入了自己的服务和网站页面。

### 说明请求为什么失败

`console.Explain(cx, err)` 返回控制台页面对失败的说明，使用用户的语言，例如令牌缺少权限、Cloudflare 要求等待五分钟、没有收到应答。其他情况则返回 Cloudflare 的原话：

```go
core.Text{ContentFunc: func() string { return console.Explain(cx, records.Err()) }}
```

没有错误时返回空字符串。代码要判断失败的类型时，用 [`session.KindOf`](clients.md#处理失败)。

## 给每个网站添加页面

网站的概览页会打开控制台自带的页面，例如 DNS 和规则。把你的页面传给 `console.Services`，它们会排在这些页面之后：

```go
func deploys() zones.Page {
	return zones.Page{
		ID: "deploys", Title: func(*core.Scope) string { return "Deploys" }, Icon: lucide.Rocket,
		View: func(_ *session.Session, zone zones.Zone, back func()) core.Node {
			return console.Page{Title: "Deploys", Back: back, Body: core.Text{Content: zone.Name}}
		},
	}
}

func myConsole(s *session.Session) core.Node {
	return console.View{Session: s, Services: console.Services(deploys())}
}
```

- `ID` 不能与控制台自带的相同，例如 `dns`、`rules`。
- `console.Page` 的 `Back` 就是页面收到的 `back`，标题前会出现返回按钮。如果标题栏由你自己画，就在那里调用它。
- 要去掉控制台自带的某些页面，可以把 `zones.View` 作为自己的服务，并在 `Pages` 里列出需要的页面。

## 只查看，不改动

给控制台一个[只读](clients.md#只读)的会话，它会显示全部内容，但不提供改动：

```go
func look(credentials session.Credentials) core.Node {
	return console.View{Session: session.New(credentials, session.Config{ReadOnly: true})}
}
```

- 用来添加内容的按钮不再显示。表单只显示内容，只能关闭；需要输入名称才能删除的内容无法确认删除。
- 其他按钮和开关仍会显示，按下后不会改动任何内容，页面会说明原因。
- 单项服务的界面（例如 `dns.View`）会拒绝同样的请求，但仍会显示表单和按钮。
- 你自己的页面可以用 `Session.ReadOnly()` 得知这一点。
- `console.SignIn` 使用同样的 `Config` 时，只申请能读取的令牌。

## 与应用保持一致

- **主题**：界面的颜色、圆角和字体取自应用的主题。
- **语言**：界面显示英文；应用有 `zh-Hans` 语言目录且用户的语言与之匹配时，显示简体中文。要支持其他语言，在[自己的语言目录](https://nsgo.dev/zh/docs/localization/)里用包的导入路径作为键加上文案，例如 `github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales`。
- **手机**：像 Flaredeck 那样在根界面里调用 `ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto})`，控件就会适应手指和小窗口。
- **刷新**：下拉页面会重新读取；离开应用三分钟以上再回来时也会，除非有对话框打开、选中了内容或有未保存的内容。
- **文件与分享**：导出 CSV 时会打开系统的保存对话框，手机上的链接可以打开系统的分享面板，都不需要应用做什么。
- **通知**：部署、构建、视频编码、上传、导入、导出、抓取或扫描结束，以及隧道断开时，会调用 `console.View.OnEnded`，应用可以据此显示通知。无论窗口是否在最前面都会调用。用 `Selected` 和 `Account` 可以打开对应的位置。
- **键盘**：界面自带刷新、查找、新建和返回的[快捷键](flaredeck.md#键盘快捷键)，控制台还有前九项服务的快捷键，以及打开[查找](flaredeck.md#查找)的 ⌘K 或 Ctrl+K。应用菜单里有相同快捷键的菜单项时，按键归菜单项。要在菜单里列出服务，可以用 `console.ServiceShortcut` 取得对应的快捷键。

## 获取凭据

`console.SignIn` 就是 Flaredeck 的登录页。它打开 Cloudflare 的令牌表单，并填好各项服务需要的权限，可以申请改动，也可以只申请读取；凭据经过验证、能访问账户后，才交给应用：

```go
console.SignIn{
	Name: "My app",
	Done: func(s *session.Session, c session.Credentials) { /* 把 c 存进钥匙串，显示 s */ },
}
```

| 字段 | 用途 |
| --- | --- |
| `Name` | 令牌在 Cloudflare 页面上的名称 |
| `Services` | 表单为哪些服务申请权限，nil 时是 `console.Services()`。传入与 `console.View` 相同的服务，令牌的权限就不会超出应用的需要 |
| `Done` | 接收会话和凭据，必填 |
| `Config` | 会话的配置，用于自己的 HTTP 客户端或地址 |
| `Demo` | 增加一个用示例数据体验的按钮，数据可以用 `cftest.Demo().Session()` |
| `TokenOnly` | 不提供 Global API Key |

`console.TokenURL(name, services, readOnly)` 是这个表单的地址，可以用在你自己的登录页上。每项服务申请的权限见[权限](signing-in.md#权限)。Cloudflare 的表单遇到不认识的键会直接忽略，不给提示，所以你自己的服务要从[它的列表](https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/#permission-reference)里选键。

## 保存凭据

界面不往磁盘写任何东西，读取到的内容只在 `console.View` 或单个界面显示期间留在内存里。令牌放在哪里由应用决定。NSGo 的 `Scope.Secrets()` 可以访问系统的钥匙串。`session.Session` 创建之后不会改变：要换一个身份登录，就新建一个会话，并用它显示新的界面。
