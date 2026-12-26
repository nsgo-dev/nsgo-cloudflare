---
title: 没有账户也能测试
description: 用 cftest 测试界面和客户端：它是内存里的 Cloudflare API，每项服务都有示例数据。
group: Go 包
order: 8
---

`cftest.Demo()` 是内存里的一个虚构 Cloudflare 账户。它的会话可以用于所有客户端和界面，测试里创建的内容会出现在下一次的列表里：

```go
package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func TestRecords(t *testing.T) {
	fake := cftest.Demo()
	_, err := dns.NewClient(fake.Session()).Create(t.Context(), cftest.ZoneID, dns.Record{Type: "A", Name: "new.example.com", Content: "192.0.2.77"})
	if err != nil {
		t.Fatal(err)
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: fake.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(900, 700))
	app.WaitFor("text:192.0.2.77", 5*time.Second)
}
```

用 `go tool nsgo test` 或 `go test` 运行。点击、输入、截图和真实窗口见 [NSGo 的测试指南](https://nsgo.dev/zh/docs/testing/)。只测试客户端时不需要 `nsgotest`。

`cftest.AccountID` 和 `cftest.ZoneID` 是第一个账户和它的区域 `example.com`。每次调用 `Demo()` 都从头开始。

## 使用自己的数据

服务的客户端能创建的内容，就像上面那样在界面启动之前用它创建，其他界面也会看到。其余的内容用 `Handle` 替换某个方法和路径的应答，JSON 的格式见 [Cloudflare 的参考文档](https://developers.cloudflare.com/api/)：

```go
fake.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
	return cftest.Page(r, []map[string]any{
		{"id": "c2547eb745079dac9320b638f5e225cf", "type": "A", "name": "shop.example.com", "content": "192.0.2.80", "ttl": 1},
	})
})
```

模式的写法与 `net/http` 相同，路径相对于 API 的根地址。处理函数返回下面其中一种：

| 应答 | 内容 |
| --- | --- |
| `cftest.Result(v)` | 放在 API 信封里的 `v` |
| `cftest.Page(r, items)` | 请求所要的那一页 `items` |
| `cftest.Raw(contentType, body)` | 原样返回 `body`，例如文件 |
| `cftest.Refuse(status, code, message)` | Cloudflare 的错误 |

`r.Decode(&v)` 读取请求的 JSON，`r.PathValue("zone")` 读取通配符。`HandleGraphQL` 应答提到某个数据集的分析查询。

## 让请求失败

`Fail` 会拒绝某个请求，直到你调用它返回的函数，示例数据随之恢复。这样测试就可以按下**重试**：

```go
func TestRetry(t *testing.T) {
	fake := cftest.Demo()
	restore := fake.Fail("GET /zones/{zone}/dns_records", cftest.Refuse(403, 9109, "Unauthorized to access requested resource"))
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: fake.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(900, 700))
	app.WaitFor("id:retry", 5*time.Second)
	restore()
	app.Press("id:retry")
	app.WaitFor("text:acme-docs.pages.dev", 5*time.Second)
}
```

- 用 `POST`、`PATCH` 或 `DELETE` 的模式让一次改动失败，用 `POST /graphql` 让所有分析查询失败。
- 要模拟 Cloudflare 的请求数限制，就返回 429，并把应答的 `Header` 设为 `http.Header{"Retry-After": {"300"}}`。
- 与连接 Cloudflare 时一样，客户端遇到 429 或 5xx 会重新发送请求，除非 `Retry-After` 超过十秒。这样的测试要多花一两秒。

完全没有应答则由传输方式决定：

```go
type offline struct{}

func (offline) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("no network") }

s := session.New(session.Credentials{Token: cftest.Token}, session.Config{HTTPClient: &http.Client{Transport: offline{}}})
```

## 检查发出了什么

`fake.Requests()` 列出到目前为止的请求，例如 `GET /zones/…/dns_records?per_page=…`。

## 从空白开始

`cftest.New()` 是没有数据的服务器，适合自己给出每个应答的测试。没有处理函数的路径返回 404。

## 在应用里提供演示

`cftest` 不打开端口，也不链接服务器，可以随应用一起发布：用 `cftest.Demo().Session()` 显示控制台即可，Flaredeck 的示例数据就是这样做的。
