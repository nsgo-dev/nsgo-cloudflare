---
title: 不带界面使用客户端
description: 在 Go 程序里查看、修改和发布 Cloudflare 上的内容，处理失败，以及调用客户端没有覆盖的接口。
group: Go 包
order: 7
---

每项服务都有一个 `Client`，使用普通的 Go 类型，底层是 Cloudflare 官方 Go SDK。下面的程序列出令牌能访问的每个账户里的网站：

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() {
	ctx := context.Background()
	s := session.New(session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}, session.Config{})
	accounts, err := s.Accounts(ctx)
	if err != nil {
		log.Fatal(session.Message(err))
	}
	for _, account := range accounts {
		list, err := zones.NewClient(s).List(ctx, account.ID)
		if err != nil {
			log.Fatal(session.Message(err))
		}
		for _, zone := range list {
			fmt.Println(account.Name, zone.ID, zone.Name)
		}
	}
}
```

只用客户端的程序不会链接任何界面，可以用 `CGO_ENABLED=0` 构建。[`examples/cli`](../../../examples/cli/main.go) 会输出一个网站的 DNS 记录。

用 `go get github.com/nsgo-dev/nsgo-cloudflare` 添加模块。每个包有哪些方法见源码，或者运行 `go doc github.com/nsgo-dev/nsgo-cloudflare/services/dns Client`。

## 查找 ID

各个方法需要账户或区域（zone，也就是网站）的 ID。上面的程序会输出区域的 ID，`Session.Accounts` 返回账户的 ID 和名称。

`workersai` 和 `aigateway` 的客户端只对应一个账户，所以 ID 传给 `NewClient`：`workersai.NewClient(s, accountID)`。

## 读取很长的列表

大多数列表会一次返回全部内容。可能非常长的列表（例如 KV 的键和 R2 的对象）则分页返回，并给出下一页的游标：

```go
func printKeys(ctx context.Context, s *session.Session, accountID, namespaceID string) error {
	client, query := kv.NewClient(s), kv.Query{Prefix: "user:"}
	for {
		page, err := client.List(ctx, accountID, namespaceID, query)
		if err != nil {
			return err
		}
		for _, key := range page.Keys {
			fmt.Println(key.Name)
		}
		if page.Cursor == "" {
			return nil
		}
		query.Cursor = page.Cursor
	}
}
```

[可以运行的示例](../../../services/kv/example_test.go)用同样的方法数出示例账户里的键。

## 修改内容

许多更新方法接收一个函数。客户端会重新读取内容，交给这个函数修改，再保存结果，所以期间在别处做的改动会保留：

```go
func pointTo(ctx context.Context, s *session.Session, zoneID, recordID, address string) error {
	_, err := dns.NewClient(s).Update(ctx, zoneID, recordID, func(r *dns.Record) error {
		r.Content = address
		return nil
	})
	return err
}
```

函数返回错误时，什么都不会保存。

## 处理失败

`session.Message(err)` 是 Cloudflare 的原话，可以直接显示。`session.KindOf(err)` 说明它的含义：

| 类别 | 含义 |
| --- | --- |
| `KindSignedOut` | Cloudflare 不接受这些凭据。有些服务在缺少权限时也这样回答，错误码是 `session.CodeAuthentication`。 |
| `KindForbidden` | 凭据缺少权限 |
| `KindNotFound` | 内容不存在 |
| `KindRateLimited` | 请求太多 |
| `KindReadOnly` | 会话[只能读取](#只读)，请求没有发出 |
| `KindOffline` | 没有收到应答 |
| `KindCanceled` | 你的 context 已取消 |
| `KindOther` | 其他情况，看错误信息最清楚 |

`session.AsAPIError(err)` 给出状态码、Cloudflare 的错误码、它要求等待的时间（`RetryAfter`），以及联系 Cloudflare 支持时要提供的 Ray ID。删除已经不存在的内容不算失败。

读取请求遇到 502、503、504 或连接中断时会重新发送，最多两次。

## 不超过速率限制

Cloudflare 每五分钟接受一个用户的 [1,200 个请求](https://developers.cloudflare.com/fundamentals/api/reference/limits/)，超过之后，接下来五分钟的请求会全部被拒绝。Cloudflare 控制台和该用户的所有令牌合并计算。要处理很多网站的程序可以改为排队等待：

```go
s := session.New(credentials, session.Config{Pace: &session.Pace{}})
```

- `Pace` 在任意五分钟内最多发出 1,000 个请求，给 Cloudflare 控制台留出余量，也可以用 `Requests` 指定数量。超出的请求会等待，直到轮到它或它的 context 结束。
- 同一个用户的多个会话要共用一个 `Pace`。它不知道其他程序发出的请求。
- GraphQL 查询、清除缓存、规则集和列表[另有限制](https://developers.cloudflare.com/fundamentals/api/reference/limits/)，`Pace` 不计算这些限制。

## 发布 Worker

`Publish` 会上传脚本和静态资源，并把全部流量交给它，效果与 `wrangler deploy` 相同。需要打包的模块请先打包好：

```go
func publish(ctx context.Context, s *session.Session, accountID string, source, auth []byte) error {
	client := workers.NewClient(s)
	err := client.Publish(ctx, accountID, workers.Upload{
		Name: "my-site", File: "index.js", Source: source,
		Modules: []workers.Module{{Name: "lib/auth.js", Content: auth}},
		Assets:  &workers.Assets{Files: os.DirFS("dist"), Binding: "ASSETS"},
	})
	if err != nil {
		return err
	}
	on := true
	_, err = client.SetWorkersDev(ctx, accountID, "my-site", &on, nil)
	return err
}
```

- 新脚本还没有地址，要用 `SetWorkersDev`、`AttachDomain` 或 `AddRoute` 给它一个。
- 再次发布时只上传改动过的文件，Worker 的机密、绑定、触发器和设置保持不变。
- `Create` 对新脚本做同样的事，但遇到同名脚本时返回 `workers.ErrExists`，不会替换它。
- `UploadVersion` 上传一个新版本，用 `Deploy` 分给它流量之前，它不接收请求。设置 `KeepAssets` 会沿用最新版本的静态文件。
- `EditableCode` 返回由单个 JavaScript 模块组成的 Worker 的代码及其所属版本，`PublishCode` 让改过的代码接收全部流量。期间如果有其他版本上传或部署，它会返回 `ErrVersionChanged`。
- 只发布静态资源时，不填 `File`、`Source` 和 `Modules`。
- `Files` 里的所有文件都会公开，包括以点开头的文件，除非用 `Assets.Ignore` 排除。顶层有 `.assetsignore` 或 `_worker.js` 时，必须设置 `Ignore`。
- 单页应用请把 `Assets.NotFoundHandling` 设为 `"single-page-application"`。

## 把文件夹上传到 R2

`UploadFolder` 把文件夹里的文件存进存储桶，键是 `Prefix` 加上文件在文件夹里的路径：

```go
func upload(ctx context.Context, s *session.Session, accountID string) error {
	folder := os.DirFS("dist")
	found, err := r2.ReadFolder(ctx, folder)
	if err != nil {
		return err
	}
	return r2.NewClient(s).UploadFolder(ctx, accountID, r2.Ref{Name: "acme-assets"}, r2.FolderUpload{Folder: folder, Files: found.Files, Prefix: "site/"})
}
```

- `ReadFolder` 找出要上传的文件。`TooLarge` 是超过单次请求上限 300 MB 的文件，`Links` 是符号链接，它不会跟随。`.DS_Store` 会被略过。
- `Taken` 返回存储桶里已经有相同键的文件，`UploadFolder` 会替换它们。
- 某个文件失败后会继续上传其他文件，最后返回 `*r2.FolderError`，里面是失败的文件。把它们作为 `Files` 再传一次即可重试。
- 每个文件是一次请求，所以文件夹很大时，给会话设置 [`Pace`](#不超过速率限制)。

## 跟随实时日志或模型的回答

`workers.Client.Tail`、`pages.Client.Tail`、`tunnels.Client.Logs` 以及 `workersai` 的 `Chat` 和 `Stream` 返回可以用 range 遍历的序列，跳出循环就会结束请求：

```go
func follow(ctx context.Context, s *session.Session, accountID string) error {
	for event, err := range workers.NewClient(s).Tail(ctx, accountID, "my-site", nil) {
		if err != nil {
			return err
		}
		fmt.Println(event.Method, event.URL, event.Outcome)
	}
	return nil
}
```

## 调用客户端没有覆盖的接口

- `s.JSON` 收发 JSON，`s.Do` 返回原始应答，`s.GraphQL` 查询分析数据。
- `s.Options()` 让 Cloudflare SDK 的任何服务都以这个会话的身份发送请求。应答丢失时 SDK 会重发请求，所以创建内容时要加上 `session.Once()`。

```go
func developmentMode(ctx context.Context, s *session.Session, zoneID string) (string, error) {
	var setting struct{ Value string }
	err := s.JSON(ctx, "GET", "zones/"+zoneID+"/settings/development_mode", nil, nil, &setting)
	return setting.Value, err
}
```

[可以运行的示例](../../../session/example_test.go)查询一个网站每天的请求数。

## 改变请求的发送方式

`session.Config` 里的 `HTTPClient` 用来换上自己的传输方式（`session.Transport` 就是平常的那一种，但可以指定代理），`BaseURL` 用于 API 前面的代理，`Options` 会加到 SDK 的每个请求上，`Pace` 用来[不超过速率限制](#不超过速率限制)，`ReadOnly` 用于[只查看的程序](#只读)，`OnRequest` 用来[记录请求](#记录请求)。会话创建之后不会改变，多个 goroutine 可以共用。

### 只读

设置 `ReadOnly` 之后，无论凭据有什么权限，可能改动内容的请求都不会发出，直接返回 `session.ErrReadOnly`：

```go
s := session.New(credentials, session.Config{ReadOnly: true})
```

- 有些读取用 POST 发送，仍然可以发出：GraphQL 查询、在 Vectorize 和 Workers 日志里搜索、一次读取 KV 的多个键、查看队列里的消息、Worker 的实时日志、域名价格，以及 Analytics Engine 的 SQL。
- 发往 D1 和 Durable Objects 的 SQL，只有每条语句都是 `SELECT`、用于查询的 `WITH`、它们的 `EXPLAIN`，或者描述表结构的 `PRAGMA` 时才会发出。
- 运行模型和用 AI Search 搜索可能产生费用，不会发出。隧道的实时日志也不能用，它要先申请一个权限更大的令牌。
- `HTTPClient()` 返回客户端本身，`ReadOnly` 管不到它。

### 记录请求

每个请求都会告知 `OnRequest`，包括 SDK 和界面发出的：

```go
s := session.New(credentials, session.Config{OnRequest: func(r session.Request) {
	slog.Info("cloudflare", "method", r.Method, "path", r.Path, "status", r.Status, "took", r.Duration, "ray", r.RayID)
}})
```

- 它拿不到请求头、查询参数和正文，因此不会接触到凭据或机密。路径里有 ID，也有名称，例如 KV 的键名。
- 没有收到应答时 `Status` 是 0；`Code` 是 Cloudflare 拒绝请求时给出的错误代码。
- 它在发送请求的 goroutine 上运行。在界面里使用时，先用 `Scope.Post` 回到引擎的 goroutine，再改动 signal。
- 实时日志，以及通过 Cloudflare 签名地址传输的文件，不经过它。
