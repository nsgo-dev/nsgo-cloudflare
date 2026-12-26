---
title: 限制
description: 哪些还没有发布，为什么没有网页版，哪些操作留在 Cloudflare 控制台，以及大小上限。
group: 概览
order: 3
---

## 尚未发布

- Flaredeck 没有安装包，也没有上架应用商店，需要[从源码构建](flaredeck.md)。
- Go 模块没有版本标签。`go get` 会取最新提交，而它依赖 NSGo 的每日构建版（[添加模块](embedding.md#添加模块)）。

## Android

Flaredeck 可以构建 Android 包，但用本存储库锁定的 NSGo 版本构建的应用一打开就会崩溃（[nsgo-dev/nsgo#5671](https://github.com/nsgo-dev/nsgo/issues/5671)）。你自己的 Android 应用在这个版本上使用这些界面也是如此。

## 没有网页版

Cloudflare 的 API 不返回 CORS 头，浏览器里的页面无法调用它。这些界面和 Flaredeck 面向 macOS、Windows、Linux、iOS 和 Android。

## 留给 Cloudflare 控制台的操作

| 服务 | 要去控制台做的事 |
| --- | --- |
| Access | 开通 Zero Trust；编辑非自托管的应用（可以查看和删除）；编辑只属于某个应用的策略。 |
| 账单 | 付款方式、账单地址、发票文件，以及更改订阅。用量和费用只有按量付费账户才有，与控制台相同。只有 Workers 和 Durable Objects 可以设置消费限额，而且 Cloudflare 尚未对所有账户提供。 |
| 账户与个人资料 | 你的邮箱、密码和双因素身份验证；谁可以使用 API。 |
| DNS | 新建和编辑 A、AAAA、CNAME、TXT、MX、NS、PTR 以外的类型。SRV 等其他类型可以查看和删除。 |
| Email Routing | 编辑表单里没有对应字段的匹配条件或操作。来自 Worker 的 Wrangler 配置的规则要在配置里改。 |
| 防火墙 | 编辑速率限制规则，这里只能查看。 |
| 列表 | 调整批量重定向规则的顺序。 |
| 通知 | 连接 PagerDuty（要在那里授权，断开可以在这里做）；让通知静默一段时间；给 Webhook 加自定义标头。已发送的通知保留 30 天，Enterprise 计划保留 90 天。 |
| 成员 | 只针对部分域名的角色，以及用户组；在这里更改角色时它们保持不变。跳过邀请邮件。 |
| Pages | 把项目连接到存储库，需在 Cloudflare 网站上进行；构建 `functions` 文件夹，上传时会略过它；一次上传超过 20,000 个文件；新建指向浏览器或 mTLS 证书的绑定，已有的可以查看和删除；由 Wrangler 文件设置的环境的绑定和运行时设置，只能查看。有存储库的项目从存储库部署，没有的则上传文件夹。 |
| 域名注册 | 手动续费、赎回和转移域名，更改联系人、转移锁和 WHOIS 显示的内容，以及注册溢价域名和注册局要求更多注册人信息的域名，例如 .us、.uk 和 .ca。域名会注册给账户的默认联系人，默认联系人和付款方式要在那里设置。 |
| 规则 | 新建和编辑页面规则，这里可以查看和删除。 |

Workers AI 里只通过 WebSocket 应答的模型不能在界面里试用。

## 大小上限

| 内容 | 上限 |
| --- | --- |
| 上传到 R2 的对象 | 300 MB，更大的要用 R2 的 S3 API |
| KV 的值 | 25 MiB |
| Worker 的静态资源 | 每个文件 25 MiB |
| 导入列表的 CSV 文件 | 32 MiB |
