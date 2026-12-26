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
  <a href="https://nsgo.dev/zh/cloudflare/"><img alt="官网" src="https://img.shields.io/badge/%E5%AE%98%E7%BD%91-nsgo.dev%2Fcloudflare-0969da"></a>
  <a href="https://nsgo.dev/zh/cloudflare/docs/"><img alt="文档" src="https://img.shields.io/badge/%E6%96%87%E6%A1%A3-nsgo.dev%2Fcloudflare-0969da"></a>
  <a href="https://nsgo.dev/sponsors/"><img alt="赞助" src="https://img.shields.io/badge/%E8%B5%9E%E5%8A%A9-nsgo.dev-ea4aaa?logo=githubsponsors&logoColor=white"></a>
</p>

<p align="center">
  把 Cloudflare 的各项服务做成 <a href="https://github.com/nsgo-dev/nsgo">NSGo</a> 应用可以直接嵌入的原生界面和 Go 客户端，以及用它们拼成的独立应用 Flaredeck。
</p>

<p align="center">
  <img src="https://sugi.moe/1d3c9b25b42fba77.png" width="860" alt="Flaredeck 显示账号里的网站">
</p>

## 覆盖的服务

账户概览；域名及其注册、DNS、电子邮件、规则、防火墙、等候室和 Web Analytics；Workers、Durable Objects、Workflows、容器、Pages、队列、K2、Flagship 和 Browser Run；R2、D1、KV、Hyperdrive、Vectorize、Analytics Engine、Pipelines 和 Secrets Store；Workers AI、AI Gateway 和 AI Search；Images、Stream 和 Realtime；Access、Gateway、设备、隧道、Workers VPC、Turnstile、列表、批量重定向、安全洞察和 URL 扫描；账户、个人资料、成员、API 令牌、审计日志、Logpush、通知和账单。每项服务是 `services/` 下的一个包，里面有 `Client` 和 `View`，应用只会链接它导入的服务。各项服务能做什么见[服务](public/zh/services.md)。

## Flaredeck

macOS、Windows、Linux、iOS 和 Android 上的 Cloudflare 客户端，支持英文和简体中文。目前还没有安装包，请用 [Go](https://go.dev/dl/) 1.27.5 或更高版本构建：

```sh
git clone https://github.com/nsgo-dev/nsgo-cloudflare
cd nsgo-cloudflare/apps/flaredeck
go tool nsgo dev
```

「用示例数据体验」不需要账户。要管理自己的账户，用 API 令牌[登录](public/zh/signing-in.md)。

## 用在自己的应用里

```sh
go get github.com/nsgo-dev/nsgo-cloudflare
```

把一项服务当作一个页面，或者显示整个控制台：

```go
s := session.New(session.Credentials{Token: token}, session.Config{})

dns.View{Session: s, ZoneID: zoneID, ZoneName: "example.com"}
console.View{Session: s}
```

不要界面时，同一个包里有客户端：

```go
records, err := dns.NewClient(s).List(ctx, zoneID)
```

## 文档

- Flaredeck：[构建与运行](public/zh/flaredeck.md)、[登录](public/zh/signing-in.md)
- Go 包：[嵌入界面](public/zh/embedding.md)、[不带界面使用客户端](public/zh/clients.md)、[没有账户也能测试](public/zh/testing.md)
- [限制](public/zh/limits.md)：哪些还没有发布，没有网页版，哪些操作留在 Cloudflare 控制台

## 参与开发

规约和一个服务该有的样子见 [AGENTS.md](../AGENTS.md)，各部分怎么拼在一起见 [ARCHITECTURE.md](ARCHITECTURE.md)，外观见 [DESIGN.md](../DESIGN.md)。

## 许可

[Apache-2.0](../LICENSE)。本项目并非 Cloudflare 出品，也未获其背书；Cloudflare 的名称和标志归其所有。
