---
title: 简介
description: 把 Cloudflare 的各项服务做成 NSGo 应用可以嵌入的原生界面和 Go 客户端，以及用它们拼成的 Cloudflare 应用 Flaredeck。
group: 概览
order: 1
---

NSGo Cloudflare 在一个存储库里提供两样东西：

- **Flaredeck**：macOS、Windows、Linux、iOS 和 Android 上的 Cloudflare 客户端，支持英文和简体中文。
- **组成它的 Go 包**：每项 Cloudflare 服务是一个包，里面的 `Client` 不需要界面就能用，`View` 则可以在 [NSGo](https://nsgo.dev/zh/docs/) 应用里显示为一个页面。

目前还没有发布任何版本：没有安装包，也没有版本标签。应用需要从源码构建，Go 会取用这些包的最新提交。

## 从哪里开始

想管理自己的账户：

1. [构建并运行 Flaredeck](flaredeck.md)，先用示例数据看看。
2. 用带有所需权限的令牌[登录](signing-in.md)。

想写程序：

1. 在[服务](services.md)里找到需要的包。
2. 在自己的应用里[嵌入界面](embedding.md)：可以是一项服务，也可以是整个控制台。
3. 或者在没有界面的程序里[使用客户端](clients.md)。
4. 两种用法都可以用内存里的 Cloudflare 账户来[测试](testing.md)。

应用和这些包不能做什么，见[限制](limits.md)。

## 并非 Cloudflare 出品

本项目并非 Cloudflare 出品，也未获其背书；Cloudflare 的名称和标志归其所有。代码采用 [Apache License 2.0](../../../LICENSE)。
