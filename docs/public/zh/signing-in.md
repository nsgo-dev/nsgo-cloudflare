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

表单会申请下面这些权限。缺少权限的服务会显示 Cloudflare 的拒绝信息，其他服务照常使用。如果只想查看、不做改动，把**编辑**改成**读取**。

表中是链接传给 [Cloudflare 令牌表单](https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/)的键，没有注明的都申请 `edit`。

| 用于 | 键 |
| --- | --- |
| 账户、成员、审计日志、Web Analytics | `account_settings`（read） |
| 网站 | `zone`、`zone_settings`、`cache`（purge）、`ssl_and_certificates`（read）、`analytics`（read） |
| DNS | `dns` |
| Email Routing | `email_routing_rule`、`email_routing_address` |
| 规则 | `dynamic_redirect`、`zone_transform_rules`、`managed_headers`、`cache_settings`、`config_settings`、`origin`、`response_compression`、`page_rules` |
| 防火墙 | `zone_waf`、`firewall_services` |
| Workers、Durable Objects、Workflows | `workers_scripts`、`workers_routes` |
| 账户各项服务的指标、Web Analytics | `account_analytics`（read） |
| Pages | `page` |
| 队列 | `queues` |
| R2 | `workers_r2` |
| D1 | `d1` |
| KV | `workers_kv_storage` |
| Hyperdrive | `query_cache` |
| Vectorize | `vectorize` |
| Workers AI | `ai` |
| AI Gateway | `aig` |
| Access | `access`、`access_acct`、`access_service_token`、`access_audit_log`（read） |
| Gateway | `teams` |
| 设备 | `teams` |
| 隧道 | `argotunnel` |
| Turnstile | `challenge_widgets` |
| 列表、批量重定向 | 不会预先填好。请在表单里加上 **Account Filter Lists: Edit** 和 **Bulk URL Redirects: Edit**。 |
| 账户的 API 令牌、R2 的访问密钥 | `account_api_tokens`（read） |

### 改动 Web Analytics 站点

预先填好的权限可以查看站点和它们的数据。要添加、删除站点或改动规则，请在表单里把 **Account Settings** 改成 **Edit**。

### 查看安全洞察

预先填好的权限不包含安全洞察。请在表单里加上 **Account Security Center Insights**：**Read** 可以查看，**Edit** 还可以归档和恢复。

### 查看和注册域名

预先填好的权限不包括这一项。请加上账户的 Registrar 权限：读取可以查看域名，写入还可以开关自动续费和注册域名，注册会向账户扣款。

填好的表单不包含 Email Sending，因为 Cloudflare 的文档没有写出它的键名。要使用网站电子邮件页面的**发送**标签页，请在账户权限中加上 **Email Sending: Edit**。

表单不会申请 Secrets Store 和 AI Search 的权限。要使用它们，请在表单里加上 **Account > Secrets Store: Edit**，或 **Account > AI Search: Edit** 和 **Account > AI Search: Run**。

### 管理 API 令牌

预先填好的权限不允许 Flaredeck 改动 API 令牌，也不允许改动同样是令牌的 R2 访问密钥。要改动它们，请用有相应权限的令牌登录：

- 管理自己的令牌：用 Cloudflare 的 **Create additional tokens** 模板创建。
- 管理账户的令牌和 R2 的访问密钥：加上 **Account API Tokens: Edit** 权限。Cloudflare 要求是超级管理员，或有权预配 API 令牌的成员。

### 管理账户、成员和个人资料

预先填好的权限只让 Flaredeck 列出成员，不能改动。要邀请成员、更改角色或移除成员，请给令牌加上 **Account Settings: Edit** 权限，并且令牌所属的用户必须是超级管理员，邮箱已经验证。更改账户的名称、滥用举报联系人和双因素要求也需要这项权限。

个人资料和所属账户归你的用户所有，要用用户令牌（不能用账户令牌）或 Global API Key。更改个人资料需要 **User Details: Edit** 权限，回复邀请和退出账户需要 **Memberships: Edit** 权限。

## 用 Global API Key 登录

选择 **Global API Key**，填写账户的邮箱和密钥。它能做该用户能做的一切，所以最好用令牌。

## 保存多个登录

**设置 > 添加另一个登录**会再次打开登录页，正在使用的登录会保留下来。例如你有第二个用户，或者另一个令牌能访问别的账户。

- 之后**设置**会按账户和令牌名称列出所有登录，选择一个就会切换过去。桌面上也可以用**文件**菜单。
- 登录页在表单下方列出它们。点旁边的垃圾桶可以把某个登录从 Flaredeck 移除，移除前会先询问。
- **设置 > 退出登录**会移除正在使用的登录，其他的保留。
- Flaredeck 启动时会打开上次使用的登录。
- 用已经保存过的令牌再次登录（例如轮换之后），会替换原来那一个。

## 从环境变量登录

没有可以打开的已保存登录时，Flaredeck 会用 `CLOUDFLARE_API_TOKEN` 里的令牌登录，并且不会保存它：

```sh
CLOUDFLARE_API_TOKEN=your-token go tool nsgo dev
```

## 凭据保存在哪里

- 保存在系统的钥匙串里：macOS 和 iOS 是钥匙串，Windows 是凭据管理器，Linux 是 Secret Service（GNOME Keyring、KWallet），Android 是 Android Keystore。
- 登录列表存放在 Flaredeck 自己的设置里，只有账户和令牌的名称，没有凭据。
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
