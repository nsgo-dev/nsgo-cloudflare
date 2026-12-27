---
title: 登录
description: 创建带有所需权限的 API 令牌并登录，了解凭据保存在哪里。
group: Flaredeck
order: 5
---

## 用 API 令牌登录

1. 在登录页点击**创建令牌**，浏览器会打开 Cloudflare 的令牌表单，权限已经填好。
2. 删掉用不到的权限（见[权限](#权限)），并把令牌限制在需要的账户和网站内。
3. 创建令牌并复制。Cloudflare 只显示一次。
4. 粘贴到 **API 令牌**，点击**连接**。

只有 Cloudflare 接受了令牌，并且它至少能访问一个账户，Flaredeck 才会保存它。只有网站权限的令牌也可以用，账户会从网站得出。

## 权限

表单会申请下面这些权限，另外还有用来列出账户的 `account_settings`（read）。缺少权限的服务会显示 Cloudflare 的拒绝信息、它用到的权限名称，以及修改令牌的按钮；之后侧边栏里会有一个锁形标记，直到该服务能够加载为止。其他服务照常使用。

如果只想查看、不做改动，请点击**创建只读令牌**：表单会把 `edit` 都换成 `read`，并去掉清除缓存的权限。实时日志还需要别的权限：Workers 的要加上 **Workers Tail: Read**，隧道的要加上 **Cloudflare Tunnel: Edit**。要查看 Logpush 作业，请把账户和网站的 **Logs** 都改成 **Edit**。要读取 Durable Objects 的数据，请把 **Workers Scripts** 改成 **Edit**。

表中是链接传给 [Cloudflare 令牌表单](https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/)的键，没有注明的都申请 `edit`。

| 用于 | 键 |
| --- | --- |
| 首页 | `account_analytics`（read）、`zone`（read）、`analytics`（read）、`argotunnel`（read）、`page`（read） |
| 网站 | `zone`、`zone_settings`、`cache`（purge）、`ssl_and_certificates`、`analytics`（read）、`billing`（read） |
| DNS | `dns` |
| 电子邮件 | `email_routing_rule`、`email_routing_address`、`workers_scripts`（read） |
| 规则 | `dynamic_redirect`、`zone_transform_rules`、`managed_headers`、`cache_settings`、`config_settings`、`origin`、`response_compression`、`page_rules` |
| 防火墙 | `zone_waf`、`firewall_services` |
| Web Analytics | `account_settings`、`account_analytics`（read）、`zone`（read） |
| Workers | `workers_scripts`、`workers_routes`、`account_analytics`（read）、`zone`（read） |
| Durable Objects、Workflows | `workers_scripts`、`account_analytics`（read） |
| Pages | `page` |
| 队列 | `queues`、`account_analytics`（read） |
| R2 对象存储 | `workers_r2`、`account_analytics`（read）、`account_api_tokens`（read）、`zone`（read） |
| D1 数据库 | `d1`、`account_analytics`（read） |
| Workers KV | `workers_kv_storage`、`account_analytics`（read） |
| Hyperdrive | `query_cache` |
| Vectorize | `vectorize` |
| Analytics Engine | `account_analytics`（read） |
| Pipelines | `workers_r2`（read） |
| Workers AI | `ai` |
| AI Gateway | `aig` |
| Images | `images` |
| Stream | `stream` |
| Access | `access`、`access_acct`、`access_service_token`、`access_audit_log`（read）、`teams`（read） |
| Gateway | `teams`、`account_analytics`（read） |
| 设备 | `teams` |
| 隧道 | `argotunnel`、`dns`、`zone`（read） |
| Turnstile | `challenge_widgets`、`account_analytics`（read） |
| 账户与个人资料 | `account_settings` |
| 成员 | `account_settings`、`zone`（read） |
| API 令牌 | `account_api_tokens`（read）、`zone`（read） |
| 审计日志 | `account_settings`（read） |
| Logpush | `account_logs`、`logs` |
| 通知 | `account_settings`、`zone`（read）、`page`（read）、`argotunnel`（read）、`access_service_token`（read） |
| 账单 | `billing`（read） |
| 列表、批量重定向 | 不会预先填好。请在表单里加上 **Account Filter Lists: Edit** 和 **Bulk URL Redirects: Edit**。 |

### 添加表单没有申请的权限

Cloudflare 的文档没有给出这些权限的键，表单不会申请。用到时请自行加上：

| 用于 | 权限 |
| --- | --- |
| Workers 保存的日志 | **Workers Observability: Read** |
| 网站的负载均衡 | **Load Balancers: Edit**，以及账户权限里的 **Load Balancing: Monitors and Pools: Edit** |
| 网站的 Zaraz | **Zaraz: Edit** |
| Workers 日志与跟踪的导出目标 | **Workers Observability: Edit** |
| Browser Run | **Browser Rendering: Edit**，控制台中也可能写作 **Browser Run: Edit** |
| Realtime | **Realtime: Edit** |
| URL 扫描 | **URL Scanner: Edit** |
| 防火墙的自动程序设置 | **Bot Management: Edit** |
| 防火墙的 HTTP DDoS 防护 | **HTTP DDoS Managed Ruleset: Edit** |
| 等候室 | **Waiting Rooms: Edit** |
| 规则里的 URL 规范化 | **Sanitize: Edit** |
| 规则里的自定义错误和错误页面 | **Custom Error Rules: Edit**、**Custom Pages: Edit** |
| 规则里的代码片段 | **Snippets: Edit** |
| 规则里的跟踪请求 | 账户的 **Allow Request Tracer: Read** |
| 规则里的 Cloud Connector | **Cloud Connector: Edit** |
| 测试 Access 策略 | **Access: Policy Test: Edit** |
| R2 存储桶的 Basin Catalog | **Workers R2 Data Catalog: Edit** |
| Pipelines | **Workers Pipelines: Edit** |
| Hyperdrive 和 Workers VPC 的证书 | **Account: SSL and Certificates: Edit**；只从已上传的证书中选择时，**Read** 即可 |
| 容器 | **Containers: Edit** |
| K2 | **K2 Config: Edit** |
| Flagship | **Flagship: Edit**，试算功能开关还需要 **Flagship: Evaluate** |
| 发送 Zero Trust 日志的 Logpush 作业 | **Zero Trust: PII: Read** |
| Workers VPC，以及在 Hyperdrive 里选择它的服务 | **Connectivity Directory: Admin** |

### 查看安全洞察

预先填好的权限不包含安全洞察。请在表单里加上 **Account Security Center Insights**：**Read** 可以查看，**Edit** 还可以归档和恢复。

### 查看和注册域名

预先填好的权限不包括这一项。请加上账户的 Registrar 权限：读取可以查看域名，写入还可以开关自动续费和注册域名，注册会向账户扣款。

填好的表单不包含 Email Sending，因为 Cloudflare 的文档没有写出它的键名。要使用网站电子邮件页面的**发送**标签页，请在账户权限中加上 **Email Sending: Edit**。

表单不会申请 Secrets Store 和 AI Search 的权限。要使用它们，请在表单里加上 **Account > Secrets Store: Edit**，或 **Account > AI Search: Edit** 和 **Account > AI Search: Run**。为 AI 网关添加提供商密钥时，密钥会存入 Secrets Store，因此也需要该权限。

账户的第一个 AI 网关如果创建于 2026 年 9 月 24 日或之后，日志就在 Workers Logs 中。要查看它们，请加上 **Workers Observability: Read**，表单同样不会申请这项权限。

### 查看和运行 Workers Builds

预先填好的权限不包括这一项。请加上 **Account > Workers CI: Edit**，Cloudflare 的指南里也叫它 Workers Builds Configuration；**Read** 可以查看构建和日志，但不能开始构建。令牌必须属于用户，Cloudflare 在这里不接受属于账户的令牌。

### 管理 API 令牌

预先填好的权限不允许 Flaredeck 改动 API 令牌，也不允许改动同样是令牌的 R2 访问密钥。要改动它们，请用有相应权限的令牌登录：

- 管理自己的令牌：用 Cloudflare 的 **Create additional tokens** 模板创建。
- 管理账户的令牌和 R2 的访问密钥：加上 **Account API Tokens: Edit** 权限。Cloudflare 要求是超级管理员，或有权预配 API 令牌的成员。

### 管理账户、成员和个人资料

填好的表单会申请 **Account Settings: Edit** 权限，用于更改账户的名称、滥用举报联系人和双因素要求，邀请成员、更改角色、移除成员，设置通知，以及改动 Web Analytics 站点。不想让 Flaredeck 改动这些，就把它改成 **Read**。改动成员时，令牌所属的用户必须是超级管理员，邮箱已经验证。

个人资料和所属账户归你的用户所有，要用用户令牌（不能用账户令牌）或 Global API Key。更改个人资料需要 **User Details: Edit** 权限，回复邀请和退出账户需要 **Memberships: Edit** 权限。

### 设置支出限额

填好的表单只申请 **Billing: Read** 权限，可以查看用量、费用和限额。要设置和删除限额，请改成 **Edit**。

## 用 Global API Key 登录

选择 **Global API Key**，填写账户的邮箱和密钥。它能做该用户能做的一切，所以最好用令牌。

## 保存多个登录

**设置 > 添加另一个登录**会再次打开登录页，正在使用的登录会保留下来。例如你有第二个用户，或者另一个令牌能访问别的账户。

- 之后**设置**会按账户和令牌名称列出所有登录，选择一个就会切换过去。桌面上也可以用**文件**菜单。
- 登录页在表单下方列出它们。点旁边的垃圾桶可以把某个登录从 Flaredeck 移除，移除前会先询问。
- **设置 > 退出登录**会移除正在使用的登录，其他的保留。
- Flaredeck 启动时会打开上次使用的登录。
- 用已经保存过的令牌再次登录（例如轮换之后），会替换原来那一个。

## 锁定 Flaredeck

打开**设置 > 离开时锁定**后，Flaredeck 会先要求面容 ID、触控 ID、指纹、Windows Hello 或设备密码，然后才显示内容。没有选择时间之前，这项功能是关闭的。

- Flaredeck 启动时是锁定的，解锁之后才会登录。
- 在其他应用后面或不可见的时间达到 1、5 或 15 分钟后会锁定。在电脑上，这么久没有使用键盘和鼠标，或者电脑从睡眠中唤醒，也会锁定。
- 解锁后，之前正在做的事情还在原处。
- 更改这项设置也需要确认身份。
- 如果无法解锁，可以点击锁定页上的**退出登录**，这会从钥匙串中删除所有已保存的登录。

只有系统能够确认身份时才会显示这项设置：Linux 上没有，没有设置密码的设备上也没有。锁定只是遮住窗口，不会加密任何内容，手机的应用切换界面仍可能显示窗口之前的内容。

## 从环境变量登录

没有可以打开的已保存登录时，Flaredeck 会用 `CLOUDFLARE_API_TOKEN` 里的令牌登录，并且不会保存它：

```sh
CLOUDFLARE_API_TOKEN=your-token go tool nsgo dev
```

## 凭据保存在哪里

- 保存在系统的钥匙串里：macOS 和 iOS 是钥匙串，Windows 是凭据管理器，Linux 是 Secret Service（GNOME Keyring、KWallet），Android 是 Android Keystore。
- 登录列表存放在 Flaredeck 自己的设置里，只有账户和令牌的名称，没有凭据。
- 代理的用户名和密码同样保存在钥匙串里。
- [小组件](flaredeck.md#小组件)只从 Flaredeck 得到数字和名称，得不到凭据。
- Flaredeck 只把凭据发往 `api.cloudflare.com`。
- 没有钥匙串时（例如没有运行相应服务的 Linux 桌面），Flaredeck 会给出提示，登录状态保持到退出应用为止。
- **设置 > 退出登录**会从钥匙串里删除正在使用的凭据。令牌本身仍然有效，直到你在 Cloudflare 删除它。

## 查看当前的登录凭据

侧边栏顶部账户名旁的信息按钮会显示账户 ID（可以复制）和正在使用的凭据：是用户令牌、账户令牌还是 Global API Key，令牌是否有效，什么时候到期。令牌有 **API Tokens: Read** 权限（账户令牌是 **Account API Tokens: Read**）时会显示它的名称，有 **User Details: Read** 权限时会显示用户的邮箱。

## 登录遇到问题

| 提示 | 怎么办 |
| --- | --- |
| Cloudflare 不接受这些凭据…… | 重新完整复制令牌，并检查它有没有过期或被删除。 |
| 这些凭据没有可访问的账户…… | 让令牌能访问某个账户或网站。 |
| 钥匙串未能保存凭据…… | 解锁或设置好系统的钥匙串，再重新登录。 |
