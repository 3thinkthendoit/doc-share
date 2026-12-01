# ai-chat

## Purpose
控制台内的 AI 对话与文档级 AI 工具：会话管理、技能、工具审批、记忆与图像生成。

## Requirements

### Requirement: 会话管理
系统应允许用户创建、重命名、删除、恢复、彻底删除 AI 会话；删除的会话进入回收站并保留 15 天后自动销毁。

#### Scenario: 会话回收站到期
- **WHEN** 已删除会话超过 15 天
- **THEN** 后台清扫任务彻底销毁该会话

### Requirement: 对话补全与取消
系统应通过 `POST /console/api/chat/sessions/:id/completions` 流式返回模型回复，并允许取消进行中的生成。

#### Scenario: 取消生成
- **WHEN** 用户在生成过程中调用 cancel
- **THEN** 流式输出停止，已生成部分保留在消息里

### Requirement: 工具审批
系统应在对文档等资源执行写操作前产生审批项（`/console/api/chat/approvals/:id`），用户批准后才执行。

#### Scenario: 拒绝审批
- **WHEN** 用户拒绝某审批
- **THEN** 对应操作不执行，对话中得到说明

### Requirement: 技能与记忆
系统应允许用户维护自己的对话技能（增删改查）与会话记忆（trust 标记），供对话时加载。

#### Scenario: 新建技能
- **WHEN** 用户提交技能名称与说明
- **THEN** 技能出现在 `/console/api/chat/skills` 列表，可在对话中使用

### Requirement: 文档级 AI 工具
系统应提供以文档为上下文的 AI 工具（读取分页、整体覆盖需 `base_version`、局部替换、HTML 单页回写等），与开放 API 共享乐观锁规则。

#### Scenario: 整体覆盖文档
- **WHEN** AI 工具以过期的 `base_version` 覆盖正文
- **THEN** 操作被拒绝并提示重新读取
