# 开发规范

## 1. 适用范围

- 本规范只用于以后新增的 PC 页面
- 不覆盖现有 H5 页面
- 不要求本轮重构历史页面
- 所有实现必须与 `design-guide.md` 使用同一套规则

## 2. 统一规则

### 2.1 断点与版心

| 锚点 | 范围 | 内容区 | Gutter | Resource 列 | Feature 列 |
| --- | --- | --- | --- | --- | --- |
| `pc-1440` | `1440-1599` | `1296` | `72` | `4` | `3` |
| `pc-1600` | `1600-1919` | `1440` | `80` | `4` | `3` |
| `pc-1920` | `1920-2559` | `1728` | `96` | `5` | `4` |
| `pc-2560` | `2560-3199` | `2240` | `120` | `6` | `5` |
| `pc-3200` | `3200-3839` | `2880` | `160` | `7` | `5` |
| `pc-3840` | `>=3840` | `3456` | `192` | `7` | `5` |

### 2.2 降级与终态

- 小于 `1440px`：允许横向滚动，不再继续压缩
- 大于 `3840px`：不继续放大，只做居中承载
- 列数、字号、间距都通过锚点变量切换，不通过 JS 测宽切换

### 2.3 字体语义

| 语义 | 1440 | 1600 | 1920 | 2560 | 3200 | 3840 |
| --- | --- | --- | --- | --- | --- | --- |
| `display-xl` | `58/68` | `60/72` | `64/76` | `72/84` | `80/92` | `90/104` |
| `heading-2` | `30/40` | `31/41` | `32/42` | `36/46` | `40/50` | `44/56` |
| `title` | `18/28` | `19/29` | `20/30` | `22/32` | `23/33` | `24/34` |
| `body` | `15/24` | `15/24` | `16/26` | `18/28` | `20/30` | `22/34` |
| `body-sm` | `13/20` | `14/22` | `14/22` | `15/23` | `16/24` | `16/24` |
| `caption` | `11/18` | `12/18` | `12/18` | `12/19` | `13/20` | `13/20` |

## 3. 项目落点

推荐目录：

```text
src/
  pages/
    web_site_front/
      pc/
  components/
    pc/
  styles/
    pc/
```

原因：

- 与 H5 页面物理隔离
- 便于代码检索和评审
- 避免 `rem` / `vw` 老写法继续扩散

## 4. 样式入口

新增 PC 页面必须：

- 页面根节点统一使用 `.pc-page`
- 使用统一 PC 样式入口
- 页面变量只挂在 `.pc-page`
- 统一消费页面级变量、容器类、网格类

示例入口：

- `examples/src/styles/adaptive-pc.scss`

## 5. Token 与变量

推荐页面变量：

```scss
.pc-page {
  --pc-page-gutter: 96px;
  --pc-content-width: 1728px;
  --pc-section-gap: 80px;
  --pc-grid-gap: 24px;
  --pc-resource-columns: 5;
  --pc-feature-columns: 4;
  --pc-font-body: 16px;
  --pc-line-body: 26px;
  --pc-accent: #00ab6b;
}
```

核心变量分组：

- 布局：`page-gutter / content-width / section-gap / grid-gap`
- 列数：`resource-columns / feature-columns`
- 文字：`display-xl / heading-2 / title / body / body-sm / caption`
- 表面：`surface / border-color / text-primary / text-secondary / accent`

## 6. 标准实现模式

### 6.1 页面壳子

```scss
.pc-page {
  width: min(100vw, 3840px);
  min-width: 1440px;
  margin: 0 auto;
}

.pc-container {
  width: min(calc(100% - (var(--pc-page-gutter) * 2)), var(--pc-content-width));
  margin: 0 auto;
}
```

### 6.2 Resource Grid

```scss
.pc-grid--resource {
  display: grid;
  grid-template-columns: repeat(var(--pc-resource-columns), minmax(0, 1fr));
  gap: var(--pc-grid-gap);
}
```

### 6.3 Feature Grid

```scss
.pc-grid--feature {
  display: grid;
  grid-template-columns: repeat(var(--pc-feature-columns), minmax(0, 1fr));
  gap: var(--pc-grid-gap);
}
```

### 6.4 Media Split

```scss
.pc-media-split {
  display: grid;
  grid-template-columns: minmax(0, 1.02fr) minmax(0, 0.98fr);
  gap: var(--pc-space-40);
}
```

### 6.5 平台壳子

平台型页面在样例中固定为 4 行，每个样例独占一行：

| 样例名称 | 壳子类型 | 代码结构 |
| --- | --- | --- |
| 资源审核列表页 | 表格页 | `.platform-toolbar` + `.platform-table` + `.platform-pagination` |
| 专题发布表单页 | 表单页 | `.platform-form` + `.platform-form__actions` |
| 资源详情双栏页 | 详情双栏 | `.platform-detail-rail` + `.platform-detail-rail__side` |
| 任务中心空状态页 | Tabs + Empty | `.platform-tabs` + `.platform-empty` + `.platform-empty__actions` |

行式容器：

```scss
.platform-case-grid {
  display: grid;
  gap: var(--pc-grid-gap);
}

.platform-case {
  display: grid;
  grid-template-columns: minmax(300px, 360px) minmax(0, 1fr);
}
```

表格页壳子：

```scss
.platform-table {
  overflow: hidden;
  background: var(--pc-surface);
  border: 1px solid var(--pc-border-color);
  border-radius: var(--pc-radius-lg);
}
```

表单页壳子：

```scss
.platform-form {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--pc-space-16) var(--pc-space-24);
}
```

详情双栏壳子：

```scss
.platform-detail-rail {
  display: grid;
  grid-template-columns: minmax(0, 1.2fr) minmax(260px, 0.8fr);
  gap: var(--pc-space-20);
}
```

Tabs + Empty 壳子：

```scss
.platform-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-8);
}

.platform-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
}
```

## 7. 图片规则

统一写法：

```scss
.pc-media > img {
  width: 100%;
  height: 100%;
}

.pc-media--cover > img {
  object-fit: cover;
}

.pc-media--contain > img {
  object-fit: contain;
}
```

规则：

- Banner、资源卡封面：`cover`
- Logo、图标、功能图示：`contain`
- 图表快照、透明素材：`contain + background`
- 不允许硬拉伸图片来适配

## 8. 明确禁止

- 禁止 `vw` 作为 PC 主适配单位
- 禁止 `rem` 作为 PC 主适配单位
- 禁止 `window.resize` 改列数、改壳子、改字号
- 禁止 Vuex 保存列数驱动布局
- 禁止新增私有断点，如 `1840 / 2176 / 2240 / 3677`
- 禁止整页缩放

## 9. 最低验收

- `1440 / 1600 / 1920 / 2560 / 3200 / 3840` 六档自测
- `<1440` 横向滚动后仍可操作
- 没有新增私有 media query
- 平台型页面使用统一壳子
- 样式与 `design-guide.md` 一致

## 10. 示例与预览

- 可运行样例：`examples/`
- 示例页：`examples/src/pages/spec/pcAdaptiveShowcase.vue`
- 浏览器预览：`preview/index.html`
