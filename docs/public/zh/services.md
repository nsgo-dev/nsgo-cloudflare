---
title: 服务
description: 覆盖了哪些 Cloudflare 服务，各在哪个包里，客户端和界面能做什么。
group: 概览
order: 2
---

下面每个包的路径都是 `github.com/nsgo-dev/nsgo-cloudflare/services/<包名>`，都有 `Client` 和 `View`。应用只会链接它导入的服务。哪些操作仍要去 Cloudflare 控制台，见[限制](limits.md#留给-cloudflare-控制台的操作)。

## 账户的服务

它们按这个顺序排在控制台的侧边栏里，包名也就是它在那里的 ID。

| 分组 | 包 | 内容 |
| --- | --- | --- |
| 域名 | `zones` | 网站：状态、流量及其主要的国家和地区、状态码、路径、主机名、浏览器与内容类型、缓存、SSL/TLS（含 HSTS 和边缘证书）、安全设置、速度与网络设置 |
| | `registrar` | 在 Cloudflare 注册的域名：到期时间、自动续费、转移锁、联系人；查找并注册其他域名 |
| 计算 | `workers` | 脚本、版本、渐进部署与回滚、绑定、变量与机密、导入 `.env`、运行时设置、定时触发及其运行记录、域名与路由、指标、账户请求数与每日免费上限的对照、实时日志与已存储的日志、日志与跟踪的记录设置，连同静态资源发布代码 |
| | `durableobjects` | 命名空间、对象、SQL 控制台、导出、指标 |
| | `workflows` | 工作流、实例的每一步、事件 |
| | `pages` | 项目、部署与构建日志、上传文件夹部署、域名、变量、Functions 的绑定与运行时、构建与 Git 设置 |
| | `queues` | 队列、消费者、消息 |
| 存储 | `r2` | 存储桶、对象浏览、公开链接与临时链接、S3 API 的访问密钥、公开访问、CORS 与生命周期、指标 |
| | `d1` | 数据库、表与列、行的浏览与筛选、SQL 控制台、指标、SQL 文件的导入与导出、迁移、时间回溯 |
| | `kv` | 命名空间、键与值、指标 |
| | `hyperdrive` | 数据库配置：连接、TLS、缓存 |
| | `vectorize` | 索引、向量、查询、元数据索引 |
| AI | `workersai` | 模型目录与试用 |
| | `aigateway` | 网关及其日志 |
| 网络与安全 | `access` | 应用、策略及其测试、用户组、登录方式、服务令牌、用户及其会话和席位、登录日志、会话时长和登录页 |
| | `gateway` | DNS 策略及其顺序、网络和 HTTP 策略的开关、DNS 位置、列表 |
| | `tunnels` | Cloudflare Tunnel：状态、主机名及其 DNS 记录和源站设置、私有路由与虚拟网络、连接器及其实时日志、令牌 |
| | `turnstile` | 小组件及其密钥 |
| | `lists` | IP 地址、主机名、AS 号和重定向的列表，CSV 导入，批量重定向 |
| 管理账户 | `account` | 账户的名称、滥用举报联系人和双因素要求；你的个人资料、所属账户、收到的邀请 |
| | `members` | 账户里的人、他们的角色、邀请 |
| | `tokens` | 用户与账户的 API 令牌 |
| | `audit` | 谁改了账户里的什么，改之前是什么 |
| | `notifications` | Cloudflare 就哪些事通知谁，Webhook、PagerDuty 服务、已发送的通知 |
| | `billing` | 按产品和日期的用量与费用、消费限额和预算提醒、订阅、账单历史 |

发布由多个模块组成或带静态资源的 Worker，只有客户端能做（[发布 Worker](clients.md#发布-worker)）。界面上可以用单个文件新建 Worker。

## 网站的服务

在控制台里，它们从网站的页面打开：

| 包 | 内容 |
| --- | --- |
| `dns` | 所有类型的 DNS 记录，扫描域名在别处的记录，DNSSEC，区域文件导入导出 |
| `email` | Email Routing：规则、目标地址、兜底规则、DNS 记录，以及活动：各种结果的邮件数量趋势和逐封记录。Email Sending：发送域名及其 DNS 记录、禁止发送的地址、测试邮件。身份验证：SPF 和 DMARC 记录及各自的编辑表单、SPF 记录检查，以及 Cloudflare 是否接收 DMARC 报告 |
| `rules` | 重定向、URL 重写、标头、缓存、配置、源站与压缩规则，托管转换，URL 规范化，页面规则 |
| `firewall` | WAF 自定义规则、IP 访问规则、速率限制规则、自动程序设置、安全事件 |

`zones` 包还把网站自己的页面做成了单独的界面：`ZoneView`、`Caching`、`SSL`、`Security` 和 `Speed`。
