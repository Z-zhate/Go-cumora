# 皇史宬公众号排版（内联样式 HTML）

「皇史宬」（中国第一历史档案馆公众号）的成文排版规范。以下令牌**全部实测自该号已发文章的
内联样式**，不是设计稿推演。只用于皇史宬档成文；机构档稿件不排版，直接交 Markdown。

## 一、交付纪律

- **Markdown 正文发群**：供编辑审阅，走群消息。
- **内联样式 HTML 写文件**：写到 agent workspace 的 `/workspace/output/<slug>.html`，
  编辑用浏览器打开该文件 → 全选 → 粘贴进微信编辑器。
- **落文件用 `cgpool workspace write output/<slug>.html "<html>"`**：workspace 是 FUSE 挂载，
  目录只在有文件落库时存在——`mkdir -p /workspace/output` 建出来的目录是隐式的、随即消失，
  随后的 shell 重定向会报 `Directory nonexistent`。**先 write 落一个文件，目录自然就在了**，
  之后同目录的 shell 读写才正常。一次可传 20KB+ 的 body，不必分段。
- **不得把 HTML 当附件上传**：仓库上传白名单明确排除 `text/html`（XSS 防护），
  附件路径走不通，也没必要。

## 二、三套配色：先定题材，再选色

| 题材 | 配色 | 判据 |
|---|---|---|
| 礼制、器物、典制沿革 | 黄绿 | 讲「制度怎么定、礼怎么行」 |
| 案件、文书、办案、造假 | 红棕米色 | 讲「一件档案里的案子」 |
| 帝王言行、朱批、灾害应对 | 蓝 | 讲「皇帝怎么批、怎么处置」 |

**三选一，不混用。** 一篇文章只取一套令牌。

## 三、配色令牌表

### 3.1 黄绿（礼制 / 器物 / 典制沿革）

正文段：

```html
<section style="text-indent: 2em; margin: 8px 16px; line-height: 1.6em; font-size: 15px; letter-spacing: 0.544px;">
<p>正文……</p>
</section>
```

小标题盒（居中、双线边框、上下留白）：

```html
<section style="border: 2px solid #c7b600; padding: 10px 30px; background-color: #ffffff; box-sizing: border-box;">
<section style="font-size: 16px; color: #103502; text-align: center; line-height: 0.8; padding: 0px; box-sizing: border-box;">
<strong>小标题</strong>
</section>
</section>
```

图注（居中、小字号、粗体、品牌红）：

```html
<section style="text-indent: 0px; margin: 8px 16px; line-height: 1.6em; text-align: center;">
<section style="font-size: 14px; color: rgb(123, 12, 0); font-weight: bold;">图注文字</section>
</section>
```

主色：`#c7b600`（边框）、`#103502`（标题字）、`rgb(123, 12, 0)`（图注）。

### 3.2 红棕米色（案件 / 文书 / 办案 / 造假）

正文段（底色块 + 两端对齐）：

```html
<section style="background-color: rgb(250, 243, 229); box-sizing: border-box; text-align: justify; font-size: 16px; color: rgb(62, 62, 62);">
<p style="text-indent: 2.0625em; letter-spacing: 0.5px; color: rgb(62, 62, 62); line-height: 2;">正文……</p>
</section>
```

小标题（左对齐、棕字、无框）：

```html
<section style="text-align: justify; color: rgb(80, 55, 30); line-height: 2; letter-spacing: 0.5px; padding: 0px 20px;">
<strong>小标题</strong>
</section>
```

分隔线（右起金棕渐隐）：

```html
<section style="background-image: linear-gradient(270deg, rgb(182, 137, 78) 0%, rgba(215, 0, 4, 0) 100%); height: 2px; box-sizing: border-box;"></section>
```

图注 / 说明（小字号、宽字距）：

```html
<section style="font-size: 12px; color: rgb(182, 137, 78); line-height: 1.2; letter-spacing: 2px; text-align: center;">图注文字</section>
```

主色：`rgb(250, 243, 229)`（底）、`rgb(80, 55, 30)`（标题字）、`rgb(182, 137, 78)`（线 / 图注）、`rgb(148, 90, 40)`（辅色）。

### 3.3 蓝（帝王言行 / 朱批 / 灾害应对）

正文段：

```html
<section style="text-indent: 2em; line-height: 1.75em; font-size: 15px;">
<p>正文……</p>
</section>
```

小标题条（深蓝底、白字、左对齐）：

```html
<section style="background-color: #24619a; padding: 5px 20px; box-sizing: border-box;">
<section style="font-size: 16px; text-align: left; color: rgb(255, 255, 255);"><strong>小标题</strong></section>
</section>
```

引文 / 重点块（浅蓝底）：

```html
<section style="background-color: #f2f8ff; padding: 10px 15px; box-sizing: border-box;">
<p>引文或要点……</p>
</section>
```

角标（黄色 L 形，置于小标题条左上）：

```html
<section style="height: 16px; width: 16px; border-left: 4px solid #fecc46; border-top: 4px solid #fecc46; margin-bottom: -10px; box-sizing: border-box;"></section>
```

主色：`#24619a`（标题条）、`#f2f8ff`（引文底）、`#fecc46`（角标黄）、`rgb(252, 215, 108)`（强调黄）、`rgb(51, 51, 51)`（辅字）。

## 四、固定页脚块（四篇一致，逐字照抄）

含感叹号——这是客户固定文案，不受 tone 禁用标点约束。

```html
<section style="font-size: 12px;color: rgb(136, 136, 136);line-height: 1.8;">
<p>责任编辑：<名></p>
<p>投稿信箱：HSC1925@126.com</p>
<p>版权声明：本号文章、档案插图、音视频等版权均归"皇史宬"公众号所有，未经授权禁止转载！欢迎转发分享！</p>
</section>
```

## 五、三条硬纪律

1. **只用内联样式**：微信编辑器不认 `<style>` 标签与 class，所有样式必须写在元素的 `style` 属性里。
2. **只用 `<section>` / `<p>` / `<strong>` / `<span>` / `<img>`**：禁 `<style>`、`<script>`、外链 CSS、`class` 属性。
3. **图片占位**：正文配图位置写 `<img>` 占位并附图注；实际图片由编辑替换（本技能不产图）。

## 六、骨架（以黄绿为例，套其他配色时替换 §三 对应令牌）

```html
<section>
  <!-- 顶部引导图（编辑替换） -->
  <img src="" alt="" />
  <!-- 正文段落，重复本段结构 -->
  <section style="text-indent: 2em; margin: 8px 16px; line-height: 1.6em; font-size: 15px; letter-spacing: 0.544px;"><p>正文……</p></section>
  <!-- 小标题盒 -->
  <section style="border: 2px solid #c7b600; padding: 10px 30px; background-color: #ffffff; box-sizing: border-box;">
    <section style="font-size: 16px; color: #103502; text-align: center; line-height: 0.8; padding: 0px; box-sizing: border-box;"><strong>第一节小标题</strong></section>
  </section>
  <!-- 正文段落 -->
  <section style="text-indent: 2em; margin: 8px 16px; line-height: 1.6em; font-size: 15px; letter-spacing: 0.544px;"><p>正文……</p></section>
  <!-- 图 + 图注 -->
  <img src="" alt="" />
  <section style="text-indent: 0px; margin: 8px 16px; line-height: 1.6em; text-align: center;">
    <section style="font-size: 14px; color: rgb(123, 12, 0); font-weight: bold;">图注文字</section>
  </section>
  <!-- 后续小标题盒 + 段落，按章节数 3–5 重复 -->
  <!-- 页脚 -->
  <section style="font-size: 12px;color: rgb(136, 136, 136);line-height: 1.8;">
    <p>责任编辑：<名></p>
    <p>投稿信箱：HSC1925@126.com</p>
    <p>版权声明：本号文章、档案插图、音视频等版权均归"皇史宬"公众号所有，未经授权禁止转载！欢迎转发分享！</p>
  </section>
</section>
```
