# 设计: change-mcp-list-compact-owner

## 现状
`mcp/mcp-server.js` 里每个工具的 `run(args)` 直接 `return apiCall(...)`，`apiCall` 把开放 API 的响应体 `JSON.parse` 后交给 `handleToolCall` 以 `JSON.stringify(out, null, 2)` 输出（非 2xx 抛 `HTTP <status>` 异常，走 `isError`）。列表类工具对应 4 处：`list_docs`（L159）、`list_projects`（L381）、`list_categories`（L436）、`list_templates`（L489），都是 `GET /openapi/v1/{docs|projects|categories|templates}`，响应形状统一为 `{data: [...], page, size, total}`。

## 方案
在 `mcp-server.js` 增加一个纯函数并在 4 个列表工具上套一层：

```js
// 列表类工具只保留属主的身份字段，邮箱 / 手机号 / 状态等不下发（每次列库都重复，占七成体积）
function compactOwners(result) {
  if (!result || !Array.isArray(result.data)) return result;
  return {
    ...result,
    data: result.data.map((item) => {
      if (!item || typeof item !== 'object' || !item.owner || typeof item.owner !== 'object') return item;
      const { id, username, nickname } = item.owner;
      return { ...item, owner: { id, username, nickname } };
    }),
  };
}
```

用法：`return compactOwners(await apiCall('GET', '/openapi/v1/categories', args));`

选择理由：
- 放在 MCP 层而不是服务端：开放 API 是给脚本用的，字段完整是它的契约；只有 AI 调用方需要省 token。
- 白名单而不是黑名单：服务端以后给 `owner` 加字段，精简结果不会跟着膨胀。
- 不改 `apiCall`：错误路径（抛异常）和非列表工具不受影响。

## 数据与接口变更
- 开放 API（`/openapi/v1`）：无变更。
- MCP 工具签名（参数 schema）：无变更；只有 `docshare_list_projects / list_categories / list_docs / list_templates` 的**返回值**里 `owner` 变为 `{id, username, nickname}`。
- `/console/mcpdoc`（模板 `web/templates/mcpdoc.html`）：在工具表下方加一行说明「列表类工具返回的 owner 仅含 id / username / nickname」，文案走 i18n 新 key `mcpdoc.tOwnerCompact`，补 `web/locales` 三种语言。

## 对现有规格的影响
与 `specs/mcp-server/spec.md` 增量一致：
- ADDED「列表类工具精简属主字段」
- MODIFIED「工具返回开放 API 原始响应」——补充列表类工具例外

## 风险与权衡
- 兼容性：若有调用方依赖列表里的 `owner.email / owner.role`，升级后拿不到。概率低（详情接口仍完整），且变更名与工单已说明；不提供开关，避免 schema 变复杂。
- `list_templates` 当前生产返回空列表，无法在生产直接验证；用本地 stub 响应覆盖单测。- `list_docs` 每条仍含完整 `content`，本次不处理（非目标）。

## 未决事项
无
