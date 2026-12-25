<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../.github/banner/zh-dark.webp">
    <img src="../.github/banner/zh-light.webp" alt="NSGo Cloudflare：Cloudflare 的各项服务，做成原生界面和 Go 客户端，以及用它们拼成的应用 Flaredeck" width="100%">
  </picture>
</p>

<p align="center">
  <a href="../README.md">English</a> |
  <strong>简体中文</strong>
</p>

<p align="center">
  把 Cloudflare 的各项服务做成 <a href="https://github.com/nsgo-dev/nsgo">NSGo</a> 应用可以直接嵌入的原生界面和 Go 客户端，以及用它们拼成的独立应用 Flaredeck。
</p>

<p align="center">
  <img src="https://sugi.moe/1d3c9b25b42fba77.png" width="860" alt="Flaredeck 显示账号里的网站">
</p>

## 覆盖的服务

每个服务是 `services/` 下的一个包，里面有 `Client` 和 `View`：

| 包 | 服务 |
| --- | --- |
| `zones` | 网站：状态、流量、缓存、SSL/TLS、网络设置 |
| `dns` | DNS 记录，区域文件导入导出 |
| `email` | Email Routing：规则、目标地址、兜底规则、DNS 记录 |
| `rules` | 重定向、URL 重写、标头、缓存、配置、源站与压缩规则，托管转换，页面规则 |
| `firewall` | WAF 自定义规则、IP 访问规则、安全事件 |
| `workers` | 脚本、连同静态资源发布代码、版本与回滚、机密、定时触发、域名、实时日志 |
| `durableobjects` | 命名空间、对象、SQL 控制台、导出、指标 |
| `workflows` | 工作流、实例的每一步、事件 |
| `pages` | 项目、部署与构建日志、域名、变量 |
| `r2` | 存储桶、对象浏览、公开访问、CORS 与生命周期 |
| `d1` | 数据库、表浏览、SQL 控制台 |
| `kv` | 命名空间、键与值 |
| `hyperdrive` | 数据库配置：连接、TLS、缓存 |
| `vectorize` | 索引、向量、查询、元数据索引 |
| `queues` | 队列、消费者、消息 |
| `workersai` | 模型目录与试用 |
| `aigateway` | 网关及其日志 |
| `access` | 应用、策略、用户组、服务令牌、登录日志 |
| `tunnels` | Cloudflare Tunnel：状态、主机名、令牌 |
| `turnstile` | 小组件及其密钥 |
| `tokens` | 用户与账户的 API 令牌 |
| `audit` | 谁改了账户里的什么，改之前是什么 |

每个包都能单独使用，应用只会链接它导入的服务。

## Flaredeck

macOS、Windows、Linux、iOS 和 Android 上的 Cloudflare 客户端，支持英文和简体中文。

```sh
git clone https://github.com/nsgo-dev/nsgo-cloudflare
cd nsgo-cloudflare/apps/flaredeck
go tool nsgo dev
```

用 [API 令牌](https://dash.cloudflare.com/profile/api-tokens)，或者邮箱加 Global API Key 登录。「创建令牌」会打开 Cloudflare 的表单并预先填好权限。用不到的可以删掉。要改动 API 令牌，得用「Create additional tokens」模板创建的令牌登录。凭据只保存在系统钥匙串里，只发往 `api.cloudflare.com`。没有账号时，「用示例数据体验」会打开一个只存在于内存里的虚构账号。

## 用在自己的应用里

```sh
go get github.com/nsgo-dev/nsgo-cloudflare
```

把一项服务当作一个页面：

```go
s := session.New(session.Credentials{Token: token}, session.Config{})

dns.View{Session: s, ZoneID: zoneID, ZoneName: "example.com"}
```

整个控制台，或者只取一部分，再加上自己的页面：

```go
console.View{Session: s}
console.View{Session: s, Services: append(console.Services(), mine)}
```

自己的页面从 `console.Page` 开始，窄窗口里它的标题栏带有回到侧边栏的按钮。页面里离开会丢的工作交给 `console.Hold`，控制台会先问再离开。

界面会跟随应用自己的主题；应用的语言目录里有英文或简体中文时，就用对应的语言显示。它不往磁盘写任何东西，令牌放在哪里由应用决定。完整的例子见 [`examples/embed`](../examples/embed/main.go)。

## 不要界面

每个服务都有一个 `Client`，用的是普通的结构体，底层是 Cloudflare 官方 Go SDK：

```go
records, err := dns.NewClient(s).List(ctx, zoneID)
```

发布网站的效果与 `wrangler deploy` 相同，需要打包的模块请先打包好。再次发布时只上传改动过的文件，Worker 的机密和绑定保持不变：

```go
err := workers.NewClient(s).Publish(ctx, accountID, workers.Upload{
	Name: "my-site", File: "index.js", Source: source,
	Modules: []workers.Module{{Name: "lib/auth.js", Content: auth}},
	Assets:  &workers.Assets{Files: os.DirFS("dist"), Binding: "ASSETS"},
})
```

`session.KindOf(err)` 说明失败属于哪一类，`session.Message(err)` 给出 Cloudflare 的原话。命令行程序的例子见 [`examples/cli`](../examples/cli/main.go)。

## 没有账号也能测试

`cftest` 是内存里的 Cloudflare API，每项服务都有可信的示例数据：

```go
fake := cftest.Demo()
fake.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
	return cftest.Refuse(403, 9109, "Unauthorized to access requested resource")
})
view := dns.View{Session: fake.Session(), ZoneID: cftest.ZoneID}
```

## 网页版

Cloudflare 的 API 不响应浏览器里的页面（不返回 CORS 头），所以没有网页版。

## 参与开发

规约和一个服务该有的样子见 [AGENTS.md](../AGENTS.md)，各部分怎么拼在一起见 [ARCHITECTURE.md](ARCHITECTURE.md)，外观见 [DESIGN.md](../DESIGN.md)。

## 许可

[Apache-2.0](../LICENSE)。本项目并非 Cloudflare 出品，也未获其背书；Cloudflare 的名称和标志归其所有。
