<template>
  <main class="pc-page pc-adaptive-showcase">
    <header class="pc-site-header">
      <div class="pc-container pc-site-header__inner">
        <div class="pc-site-header__brand">
          <span class="pc-site-header__mark"></span>
          <div class="pc-site-header__brand-copy">
            <strong>元数云 PC Spec</strong>
            <span>Adaptive System</span>
          </div>
        </div>
        <nav class="pc-site-header__nav" aria-label="Site sections">
          <a href="#hero">总览</a>
          <a href="#matrix">支持策略</a>
          <a href="#resources">资源卡</a>
          <a href="#platforms">平台壳子</a>
          <a href="#footer">页脚</a>
        </nav>
        <div class="pc-site-header__actions">
          <span class="pc-site-header__badge">1440-3840</span>
          <button class="pc-button pc-button--secondary pc-button--sm" type="button">
            查看样例集
          </button>
        </div>
      </div>
    </header>

    <section id="hero" class="pc-hero">
      <div class="pc-container pc-hero__container">
        <div class="pc-hero__content">
          <p class="pc-hero__eyebrow">PC Adaptive Showcase</p>
          <h1 class="pc-hero__title">新增 PC 页面统一自适应开发样板</h1>
          <p class="pc-hero__desc">
            这个示例页覆盖首页展示模块、资源列表模块、图文双栏模块、媒体规则模块，
            以及表格页、表单页、详情双栏页、Tabs/空状态页四类平台型页面案例，用来展示 1440 到 3840 的统一适配方式。
          </p>
          <div class="pc-hero__actions">
            <a class="pc-button pc-button--primary" href="#resources">查看展示样例</a>
            <a class="pc-button pc-button--secondary" href="#platforms">查看平台案例</a>
          </div>
        </div>
        <div class="pc-hero__visual">
          <div class="hero-visual-card hero-visual-card--large">
            <span class="hero-visual-card__title">1440 - 3840</span>
            <span class="hero-visual-card__meta">统一断点与 Token</span>
          </div>
          <div class="hero-visual-card hero-visual-card--small">
            <span class="hero-visual-card__title">5 / 6 / 7 列</span>
            <span class="hero-visual-card__meta">列表自动切换</span>
          </div>
        </div>
      </div>
    </section>

    <section class="pc-section">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Typography"
          title="统一标题、正文和区块节奏"
          description="所有新页面统一使用语义字号和统一区块节奏，避免再在业务组件里临时调大调小。"
        />
        <div class="intro-panel">
          <div class="intro-panel__item">
            <span class="intro-panel__label">正文宽度</span>
            <p class="intro-panel__value">建议正文和说明文案最大阅读宽度控制在 720 到 880 之间。</p>
          </div>
          <div class="intro-panel__item">
            <span class="intro-panel__label">标题层级</span>
            <p class="intro-panel__value">Display、Heading、Title、Body 四个层级保持一致，不做页面私调。</p>
          </div>
          <div class="intro-panel__item">
            <span class="intro-panel__label">节奏控制</span>
            <p class="intro-panel__value">区块上下留白随锚点联动增大，宽屏优先增留白，不做整页缩放。</p>
          </div>
        </div>
      </div>
    </section>

    <section id="matrix" class="pc-section pc-section--muted">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Support Matrix"
          title="用样例直接看六档宽度下的结构变化"
          description="这里不解释文档规则，只通过样例卡片说明 1440 到 3840 下页面应该如何增留白、增列数和收束内容。"
        />
        <div class="policy-grid">
          <article v-for="item in supportCardList" :key="item.id" class="policy-card">
            <span class="policy-card__tag">{{ item.tag }}</span>
            <h3 class="policy-card__title">{{ item.title }}</h3>
            <p class="policy-card__desc">{{ item.desc }}</p>
            <ul class="policy-card__list">
              <li v-for="point in item.points" :key="point">{{ point }}</li>
            </ul>
          </article>
        </div>
      </div>
    </section>

    <section id="resources" class="pc-section">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Dense Card Grid"
          title="资源卡列数由统一断点控制"
          description="资源卡列表固定按照 4 / 4 / 5 / 6 / 7 / 7 列变化，不再通过 JS 或 Vuex 计算列数。"
        />
        <div class="pc-grid pc-grid--resource">
          <PcResourceCard
            v-for="item in filteredResourceList"
            :key="item.id"
            :item="item"
          />
        </div>
      </div>
    </section>

    <section class="pc-section pc-section--muted">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Feature Grid"
          title="功能卡使用独立列数规则"
          description="Feature Grid 的列数和资源卡不同，适合能力介绍、平台价值和方案入口。"
        />
        <div class="pc-grid pc-grid--feature">
          <article
            v-for="item in featureList"
            :key="item.id"
            class="feature-card"
          >
            <span class="feature-card__index">0{{ item.id }}</span>
            <h3 class="feature-card__title">{{ item.title }}</h3>
            <p class="feature-card__desc">{{ item.desc }}</p>
          </article>
        </div>
      </div>
    </section>

    <section id="media" class="pc-section">
      <div class="pc-container">
        <div class="pc-media-split">
          <div class="pc-media-split__visual">
            <div class="pc-media-split__canvas">
              <span class="pc-media-split__badge">Media Split</span>
              <h3>双栏区在 1440 使用紧凑态，在 1920 及以上恢复标准双栏。</h3>
            </div>
          </div>
          <div class="pc-media-split__content">
            <PcSectionTitle
              eyebrow="Media Split"
              title="图文双栏禁止整体缩放"
              description="图文双栏通过比例、间距和容器宽度变化来适配，紧凑态可以收紧比例，但不能用缩放替代布局调整。"
            />
            <ul class="pc-bullet-list">
              <li>1440 和 1600 下采用紧凑双栏。</li>
              <li>1920 以上恢复标准双栏比例。</li>
              <li>3200 以上主要增加留白和 gap，而不是继续加大字号。</li>
            </ul>
          </div>
        </div>
      </div>
    </section>

    <section class="pc-section">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Image Treatment"
          title="图片填充方式需要在页面里被直接看见"
          description="同样是媒体容器，不同组件的图片处理方式并不一样。这里用真实图片展示 cover、contain、contain + background 和头像裁切的差别。"
        />
        <div class="media-rule-grid">
          <article
            v-for="item in imageExampleList"
            :key="item.id"
            class="media-rule-card"
          >
            <div
              class="pc-media-frame"
              :class="[
                `pc-media-frame--${item.mode}`,
                `pc-media-frame--${item.ratio}`,
              ]"
            >
              <img :src="item.src" :alt="item.title" />
            </div>
            <div class="media-rule-card__body">
              <div class="media-rule-card__head">
                <h3 class="media-rule-card__title">{{ item.title }}</h3>
                <span class="media-rule-card__mode">{{ item.mode }}</span>
              </div>
              <p class="media-rule-card__desc">{{ item.desc }}</p>
            </div>
          </article>
        </div>
      </div>
    </section>

    <section id="stats" class="pc-section pc-section--muted">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Stats"
          title="数据区通过留白和数字层级强化宽屏体验"
          description="宽屏时优先拉开统计卡之间的节奏，数字字号和说明文字维持语义层级。"
        />
        <div class="stats-grid">
          <article v-for="item in statsList" :key="item.id" class="stats-card">
            <strong class="stats-card__value">{{ item.value }}</strong>
            <span class="stats-card__label">{{ item.label }}</span>
            <p class="stats-card__desc">{{ item.desc }}</p>
          </article>
        </div>
      </div>
    </section>

    <section id="filter" class="pc-section">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Filter + List"
          title="筛选区允许换行，但遵循统一间距"
          description="筛选栏的按钮、标签和搜索输入区统一纳入 Token 体系，避免写出局部断点补丁。"
        />
        <div class="filter-shell">
          <div class="filter-chips">
            <button
              v-for="item in filterList"
              :key="item"
              type="button"
              class="filter-chip"
              :class="{ 'is-active': item === activeFilter }"
              @click="handleFilterChange(item)"
            >
              {{ item }}
            </button>
          </div>
          <div class="filter-tools">
            <span class="filter-tools__label">当前筛选：</span>
            <strong class="filter-tools__value">{{ activeFilterLabel }}</strong>
          </div>
        </div>
        <div class="pc-grid pc-grid--resource pc-grid--compact">
          <PcResourceCard
            v-for="item in filteredResourceList.slice(0, 4)"
            :key="`${item.id}-compact`"
            :item="item"
          />
        </div>
      </div>
    </section>

    <section id="platforms" class="pc-section pc-section--muted">
      <div class="pc-container">
        <PcSectionTitle
          eyebrow="Platform Modules"
          title="平台型页面也要有统一壳子，不只规范展示卡片"
          description="下面直接展示 4 个详细案例：表格页、表单页、详情双栏页、Tabs + 空状态页。每个案例独占一行，左侧说明场景，右侧展开完整壳子。"
        />
        <div class="platform-case-grid">
          <article class="platform-case">
            <div class="platform-case__head">
              <span class="platform-case__tag">Table Case</span>
              <h3 class="platform-case__title">资源审核列表页</h3>
              <p class="platform-case__desc">
                用统一工具栏、表格壳子和分页区承载高密度信息。宽屏时优先拉开外壳与列间距，而不是压缩内容。
              </p>
            </div>
            <div class="platform-case__body">
              <div class="platform-toolbar">
                <div class="platform-toolbar__chips">
                  <span v-for="item in tableCaseFilters" :key="item" class="platform-chip">{{ item }}</span>
                </div>
                <div class="platform-toolbar__actions">
                  <span class="platform-search">关键词 / 资源名 / 提交人</span>
                  <button class="platform-action">批量通过</button>
                </div>
              </div>
              <div class="platform-table">
                <div class="platform-table__row platform-table__row--head">
                  <span>资源名称</span>
                  <span>类型</span>
                  <span>提交人</span>
                  <span>状态</span>
                  <span>更新时间</span>
                </div>
                <div v-for="row in tableCaseRows" :key="row.name" class="platform-table__row">
                  <span>{{ row.name }}</span>
                  <span>{{ row.type }}</span>
                  <span>{{ row.owner }}</span>
                  <span><i :class="['platform-status', `is-${row.statusKey}`]"></i>{{ row.status }}</span>
                  <span>{{ row.updatedAt }}</span>
                </div>
              </div>
              <div class="platform-case__foot">
                <span>共 128 条记录，当前第 1 页</span>
                <div class="platform-pagination">
                  <span class="platform-page is-active">1</span>
                  <span class="platform-page">2</span>
                  <span class="platform-page">3</span>
                  <span class="platform-page">下一页</span>
                </div>
              </div>
            </div>
          </article>

          <article class="platform-case">
            <div class="platform-case__head">
              <span class="platform-case__tag">Form Case</span>
              <h3 class="platform-case__title">专题发布表单页</h3>
              <p class="platform-case__desc">
                统一标签宽度、输入区、辅助说明和底部操作区。表单主体收束，不因为宽屏就把输入区拉成过长的横向条带。
              </p>
            </div>
            <div class="platform-case__body">
              <div class="platform-form">
                <div v-for="item in formCaseFields" :key="item.label" class="platform-form__item">
                  <span class="platform-form__label">{{ item.label }}</span>
                  <div class="platform-form__control">
                    <span class="platform-input">{{ item.value }}</span>
                    <small v-if="item.tip" class="platform-form__tip">{{ item.tip }}</small>
                  </div>
                </div>
              </div>
              <div class="platform-case__foot">
                <span>自动保存：30 秒前</span>
                <div class="platform-form__actions">
                  <button class="platform-secondary-action">保存草稿</button>
                  <button class="platform-action">提交发布</button>
                </div>
              </div>
            </div>
          </article>

          <article class="platform-case">
            <div class="platform-case__head">
              <span class="platform-case__tag">Detail Rail</span>
              <h3 class="platform-case__title">资源详情双栏页</h3>
              <p class="platform-case__desc">
                主内容负责阅读和说明，侧栏负责状态、标签、负责人和操作按钮。宽屏增加空白，不拉宽正文段落。
              </p>
            </div>
            <div class="platform-case__body">
              <div class="platform-detail-rail">
                <div class="platform-detail-rail__main">
                  <div v-for="item in detailCaseSections" :key="item.title" class="platform-detail-block">
                    <h4>{{ item.title }}</h4>
                    <p>{{ item.desc }}</p>
                  </div>
                </div>
                <aside class="platform-detail-rail__side">
                  <div class="platform-side-card">
                    <h4>资产信息</h4>
                    <div v-for="item in detailCaseMeta" :key="item.label" class="platform-meta-row">
                      <span>{{ item.label }}</span>
                      <strong>{{ item.value }}</strong>
                    </div>
                  </div>
                  <div class="platform-side-card">
                    <h4>快捷操作</h4>
                    <div class="platform-side-actions">
                      <button class="platform-action">立即下载</button>
                      <button class="platform-secondary-action">加入收藏</button>
                    </div>
                  </div>
                </aside>
              </div>
            </div>
          </article>

          <article class="platform-case">
            <div class="platform-case__head">
              <span class="platform-case__tag">Tabs + Empty</span>
              <h3 class="platform-case__title">任务中心空状态页</h3>
              <p class="platform-case__desc">
                Tabs、筛选条和空状态回到同一套页面壳子里。空状态不再临时拼图，按钮、说明和推荐入口保持统一层级。
              </p>
            </div>
            <div class="platform-case__body">
              <div class="platform-tabs">
                <span
                  v-for="item in tabsCaseItems"
                  :key="item"
                  class="platform-tabs__item"
                  :class="{ 'is-active': item === '待处理' }"
                >
                  {{ item }}
                </span>
              </div>
              <div class="platform-empty">
                <div class="platform-empty__icon"></div>
                <strong class="platform-empty__title">当前筛选下暂无待处理任务</strong>
                <p class="platform-empty__desc">可以切换到“全部任务”查看历史记录，或新建一个审核流程作为演示样例。</p>
                <div class="platform-empty__actions">
                  <button class="platform-action">新建任务</button>
                  <button class="platform-secondary-action">查看历史记录</button>
                </div>
              </div>
            </div>
          </article>
        </div>
      </div>
    </section>

    <section class="pc-section">
      <div class="pc-container">
        <div class="cta-shell">
          <div class="cta-shell__content">
            <p class="cta-shell__eyebrow">CTA</p>
            <h2 class="cta-shell__title">把这页当作新增 PC 页的统一起点</h2>
            <p class="cta-shell__desc">
              后续新增页面优先从这个样例集复制对应壳子，再替换为业务内容。首页、列表页、详情页和平台页都可以从这里拆模板。
            </p>
          </div>
          <div class="cta-shell__actions">
            <a class="pc-button pc-button--primary" href="#hero">回到顶部</a>
            <a class="pc-button pc-button--secondary" href="#platforms">查看平台案例</a>
          </div>
        </div>
      </div>
    </section>

    <footer id="footer" class="pc-site-footer">
      <div class="pc-container">
        <div class="pc-site-footer__main">
          <div class="pc-site-footer__brand-block">
            <strong>元数云 PC Adaptive Spec</strong>
            <p>统一新增 PC 页面的版心、字体、列表、媒体和头尾部规范，减少重复沟通成本。</p>
          </div>
          <div class="pc-site-footer__col">
            <h3>布局</h3>
            <a href="#hero">页眉与 Hero</a>
            <a href="#resources">资源卡网格</a>
            <a href="#media">双栏图文</a>
          </div>
          <div class="pc-site-footer__col">
            <h3>平台案例</h3>
            <a href="#platforms">表格页</a>
            <a href="#platforms">表单页</a>
            <a href="#platforms">详情双栏</a>
            <a href="#platforms">Tabs/空状态</a>
          </div>
          <div class="pc-site-footer__col">
            <h3>样例说明</h3>
            <p>这个页面只保留样例展示，不再承载文档链接。重点是让各类页面壳子可以被直接看见和复制。</p>
          </div>
        </div>
        <div class="pc-site-footer__meta">
          <span>2026 YuanShuCloud Adaptive Spec</span>
          <span>For new PC pages only</span>
        </div>
      </div>
    </footer>
  </main>
</template>

<script>
import heroImage from "@project/assets/img/ai_banner.webp";
import resourceCoverImage from "@project/assets/img/design-zone-cover.png";
import logoImage from "@project/assets/img/logo-web.png";
import chartImage from "@project/assets/img/course.png";
import avatarImage from "@project/assets/img/userHeader.png";
import PcSectionTitle from "@/components/spec/PcSectionTitle.vue";
import PcResourceCard from "@/components/spec/PcResourceCard.vue";

export default {
  name: "WebsiteNuxtPcAdaptiveShowcase",
  components: {
    PcSectionTitle,
    PcResourceCard,
  },
  data() {
    return {
      activeFilter: "全部",
      filterList: ["全部", "平台能力", "AI 应用", "营销工具", "行业方案"],
      resourceList: [
        {
          id: 1,
          title: "数字资产管理",
          tag: "平台能力",
          badge: "Asset Hub",
          desc: "统一展示资源卡结构，并通过统一列数控制不同锚点下的排布变化。",
          category: "基础平台",
          updatedAt: "2026-06",
        },
        {
          id: 2,
          title: "智能内容生产",
          tag: "AI 应用",
          badge: "Content AI",
          desc: "说明页面不再使用 JS 测宽切列，而是由 CSS Token 控制网格。",
          category: "AI 创作",
          updatedAt: "2026-06",
        },
        {
          id: 3,
          title: "营销物料生成",
          tag: "营销工具",
          badge: "Marketing",
          desc: "宽屏下优先增加卡片列数和留白，而不是无限拉大组件尺寸。",
          category: "营销能力",
          updatedAt: "2026-05",
        },
        {
          id: 4,
          title: "企业专题站模板",
          tag: "行业方案",
          badge: "Landing Page",
          desc: "专题页、品牌页和能力页可以共用相同的容器与标题体系。",
          category: "专题模板",
          updatedAt: "2026-05",
        },
        {
          id: 5,
          title: "可视化数据模块",
          tag: "平台能力",
          badge: "Dashboard",
          desc: "数据区通过层级和留白增强信息密度，不依赖局部字号补丁。",
          category: "数据能力",
          updatedAt: "2026-04",
        },
        {
          id: 6,
          title: "智能发布分发",
          tag: "AI 应用",
          badge: "Publish",
          desc: "统一的筛选栏与卡片列表组合，适合用于列表页和内容页推荐区。",
          category: "分发工具",
          updatedAt: "2026-04",
        },
      ],
      featureList: [
        {
          id: 1,
          title: "统一栅格",
          desc: "所有新增页面必须基于同一套 12 栏布局体系开发。",
        },
        {
          id: 2,
          title: "统一字体",
          desc: "字号只通过语义 Token 控制，不由业务组件自己决定。",
        },
        {
          id: 3,
          title: "统一容器",
          desc: "版心、gutter 和内容宽度由页面级变量统一管理。",
        },
        {
          id: 4,
          title: "统一列数",
          desc: "资源卡和功能卡各自有固定的列数变化规则。",
        },
        {
          id: 5,
          title: "统一节奏",
          desc: "宽屏主要放大区块节奏与留白，而不是继续无限放大组件。",
        },
      ],
      supportCardList: [
        {
          id: 1,
          tag: "Viewport",
          title: "6 档主验收宽度",
          desc: "设计稿、开发和 QA 都按同一套锚点检查，而不是只盯住 1920 一档。",
          points: ["1440 / 1600 / 1920 / 2560 / 3200 / 3840", "主验收以 CSS 像素宽度为准"],
        },
        {
          id: 2,
          tag: "Fallback",
          title: "<1440 只做稳定降级",
          desc: "小于最小宽度时允许横向滚动，但不允许内容重叠、不可读或不可点击。",
          points: ["不再继续压缩布局", "不为 1366 单独再做一套新断点"],
        },
        {
          id: 3,
          tag: "Runtime",
          title: "项目接入走 PC 目录",
          desc: "新增 PC 页推荐进入 `/pc/` 目录，和 H5 rem 体系物理隔离，减少误伤。",
          points: ["统一 `.pc-page` 根容器", "统一 `adaptive-pc.scss` 样式入口"],
        },
        {
          id: 4,
          tag: "Review",
          title: "验收先看规则，再看视觉",
          desc: "页面只要声称遵循 V2，就必须通过断点、Token、模块壳子和图片策略检查。",
          points: ["禁止 JS 测宽改列数", "禁止新增私有 media query"],
        },
      ],
      imageExampleList: [
        {
          id: 1,
          title: "Hero 主视觉",
          mode: "cover",
          ratio: "hero",
          desc: "Banner 视觉优先铺满容器，允许裁切，但主体要落在安全区内。",
          src: heroImage,
        },
        {
          id: 2,
          title: "资源卡封面",
          mode: "cover",
          ratio: "card",
          desc: "资源卡封面统一按 4:3 处理，保持卡片列表的视觉稳定。",
          src: resourceCoverImage,
        },
        {
          id: 3,
          title: "Logo / 品牌图",
          mode: "contain",
          ratio: "logo",
          desc: "Logo 和品牌图标必须完整显示，不应被裁切，也不能被强拉伸。",
          src: logoImage,
        },
        {
          id: 4,
          title: "图表快照 / 透明素材",
          mode: "contain-bg",
          ratio: "chart",
          desc: "图表快照和透明素材使用 contain，并配稳定背景避免视觉漂浮。",
          src: chartImage,
        },
        {
          id: 5,
          title: "头像裁切",
          mode: "cover",
          ratio: "avatar",
          desc: "头像统一使用居中偏上的 cover 裁切，优先保证主体完整可识别。",
          src: avatarImage,
        },
      ],
      statsList: [
        {
          id: 1,
          value: "1440-3840",
          label: "统一适配区间",
          desc: "PC 页面最小与最大宽度控制范围。",
        },
        {
          id: 2,
          value: "6",
          label: "统一锚点",
          desc: "从紧凑态到 4K 最终态的固定断点体系。",
        },
        {
          id: 3,
          value: "2",
          label: "标准列表模型",
          desc: "资源卡列数和 Feature 卡列数分别独立控制。",
        },
        {
          id: 4,
          value: "0",
          label: "新增私有断点",
          desc: "未来新页面不再写散落在组件里的私有 media query。",
        },
      ],
      tableCaseFilters: ["全部资源", "待审核", "已通过", "已驳回", "高优先级"],
      tableCaseRows: [
        {
          name: "城市更新专题头图组",
          type: "图片集",
          owner: "刘青 / 市场团队",
          status: "待审核",
          statusKey: "pending",
          updatedAt: "2026-06-11 10:24",
        },
        {
          name: "春季会展三维展台包",
          type: "3D 素材",
          owner: "孙唯 / 创作中心",
          status: "已通过",
          statusKey: "success",
          updatedAt: "2026-06-11 09:48",
        },
        {
          name: "人才培养专题课程封面",
          type: "课程封面",
          owner: "赵楠 / 教培团队",
          status: "已驳回",
          statusKey: "danger",
          updatedAt: "2026-06-10 18:12",
        },
        {
          name: "工业仿真演示视频片段",
          type: "视频",
          owner: "何潇 / 交付团队",
          status: "待审核",
          statusKey: "pending",
          updatedAt: "2026-06-10 15:36",
        },
      ],
      formCaseFields: [
        { label: "专题名称", value: "2026 元数云城市更新能力专题", tip: "标题建议控制在 24 个字以内" },
        { label: "所属栏目", value: "城市更新 / 行业解决方案" },
        { label: "发布范围", value: "官网专题页 + 资源中心推荐位" },
        { label: "负责人", value: "周岚 / 市场运营中心", tip: "用于同步状态与发布回执" },
        { label: "上线时间", value: "2026-06-18 10:00" },
        { label: "摘要说明", value: "聚焦案例、素材、演示视频和平台能力四个板块" },
      ],
      detailCaseSections: [
        {
          title: "项目概览",
          desc: "该资源包包含专题封面、延展海报、视频预告片和统一标签体系，适用于城市更新类专题活动的完整发布链路。",
        },
        {
          title: "内容组成",
          desc: "内含 12 张主视觉图、4 条短视频、1 套三维场景封面和配套 CTA 模块，适合官网、资源中心和活动页共用。",
        },
        {
          title: "使用建议",
          desc: "宽屏页面优先扩留白与说明段落，不要为了铺满版面把正文横向拉长；侧栏承载状态、负责人和操作即可。",
        },
      ],
      detailCaseMeta: [
        { label: "资源类型", value: "专题资源包" },
        { label: "版本", value: "V3.2" },
        { label: "更新时间", value: "2026-06-11" },
        { label: "负责人", value: "周岚" },
      ],
      tabsCaseItems: ["待处理", "全部任务", "已完成", "已归档"],
    };
  },
  computed: {
    activeFilterLabel() {
      return this.activeFilter;
    },
    filteredResourceList() {
      if (this.activeFilter === "全部") {
        return this.resourceList;
      }

      return this.resourceList.filter((item) => item.tag === this.activeFilter);
    },
  },
  methods: {
    handleFilterChange(filter) {
      this.activeFilter = filter;
    },
  },
};
</script>

<style lang="scss" scoped>
@use "../../styles/adaptive-pc.scss" as *;

.pc-page {
  @include pc-page-shell;

  --pc-page-min-width: 1440px;
  --pc-page-max-width: 3840px;
  --pc-page-gutter: 96px;
  --pc-content-width: 1728px;
  --pc-section-gap: 80px;
  --pc-grid-gap: 24px;
  --pc-resource-columns: 5;
  --pc-feature-columns: 4;
  --pc-space-4: 4px;
  --pc-space-8: 8px;
  --pc-space-12: 12px;
  --pc-space-16: 16px;
  --pc-space-20: 20px;
  --pc-space-24: 24px;
  --pc-space-32: 32px;
  --pc-space-40: 40px;
  --pc-space-48: 48px;
  --pc-space-64: 64px;
  --pc-space-80: 80px;
  --pc-space-96: 96px;
  --pc-font-display-xl: 64px;
  --pc-line-display-xl: 76px;
  --pc-font-heading-2: 32px;
  --pc-line-heading-2: 42px;
  --pc-font-title: 20px;
  --pc-line-title: 30px;
  --pc-font-body: 16px;
  --pc-line-body: 26px;
  --pc-font-body-sm: 14px;
  --pc-line-body-sm: 22px;
  --pc-font-caption: 12px;
  --pc-line-caption: 18px;
  --pc-radius-sm: 6px;
  --pc-radius-md: 8px;
  --pc-radius-lg: 8px;
  --pc-page-bg: #f3f5f9;
  --pc-surface: #ffffff;
  --pc-surface-muted: #eef2f7;
  --pc-border-color: rgba(24, 32, 51, 0.08);
  --pc-text-primary: #182033;
  --pc-text-secondary: rgba(24, 32, 51, 0.68);
  --pc-text-muted: rgba(24, 32, 51, 0.52);
  --pc-accent: #00ab6b;
  --pc-accent-strong: #008d59;
  --pc-shadow-card: 0 10px 24px rgba(24, 32, 51, 0.06);
  --pc-header-height: 64px;
  --pc-hero-title-max: 820px;
  --pc-prose-max: 880px;
  --pc-detail-rail-width: 320px;
  --pc-panel-padding: 24px;

  background:
    linear-gradient(rgba(24, 32, 51, 0.035) 1px, transparent 1px),
    linear-gradient(90deg, rgba(24, 32, 51, 0.035) 1px, transparent 1px),
    linear-gradient(180deg, #f6f8fb 0%, #eef2f7 100%);
  background-size: 48px 48px, 48px 48px, auto;
  color: var(--pc-text-primary);
}

.pc-container {
  width: min(calc(100% - (var(--pc-page-gutter) * 2)), var(--pc-content-width));
  margin: 0 auto;
}

.pc-site-header {
  position: sticky;
  top: 0;
  z-index: 20;
  border-bottom: 1px solid rgba(24, 32, 51, 0.08);
  background: rgba(246, 248, 251, 0.9);
  backdrop-filter: blur(16px);
}

.pc-site-header__inner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: 64px;
  gap: var(--pc-space-24);
}

.pc-site-header__brand,
.pc-site-header__actions {
  display: flex;
  align-items: center;
  gap: var(--pc-space-12);
}

.pc-site-header__mark {
  width: 22px;
  height: 22px;
  border: 2px solid var(--pc-accent);
  border-radius: 6px;
  background:
    linear-gradient(90deg, transparent 46%, var(--pc-accent) 46%, var(--pc-accent) 54%, transparent 54%),
    linear-gradient(0deg, transparent 46%, var(--pc-accent) 46%, var(--pc-accent) 54%, transparent 54%);
}

.pc-site-header__brand-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;

  strong {
    font-size: var(--pc-font-body-sm);
    line-height: var(--pc-line-body-sm);
  }

  span {
    font-size: var(--pc-font-caption);
    line-height: var(--pc-line-caption);
    color: var(--pc-text-muted);
  }
}

.pc-site-header__nav {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-8);

  a {
    display: inline-flex;
    align-items: center;
    height: 34px;
    padding: 0 14px;
    border: 1px solid rgba(24, 32, 51, 0.08);
    border-radius: 999px;
    background: rgba(255, 255, 255, 0.72);
    color: var(--pc-text-secondary);
    font-size: var(--pc-font-body-sm);
    text-decoration: none;

    &:hover {
      border-color: rgba(0, 171, 107, 0.35);
      color: var(--pc-accent);
    }
  }
}

.pc-site-header__badge {
  display: inline-flex;
  align-items: center;
  height: 34px;
  padding: 0 14px;
  border: 1px solid rgba(24, 32, 51, 0.08);
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.72);
  color: var(--pc-text-secondary);
  font-size: var(--pc-font-body-sm);
}

.pc-section {
  padding: var(--pc-section-gap) 0;
}

.pc-section--muted {
  background: rgba(255, 255, 255, 0.48);
}

.pc-grid {
  display: grid;
  gap: var(--pc-grid-gap);
}

.pc-grid--resource {
  grid-template-columns: repeat(var(--pc-resource-columns), minmax(0, 1fr));
}

.pc-grid--feature {
  grid-template-columns: repeat(var(--pc-feature-columns), minmax(0, 1fr));
}

.pc-grid--compact {
  margin-top: var(--pc-space-24);
}

.pc-hero {
  padding: calc(var(--pc-section-gap) + var(--pc-space-24)) 0 var(--pc-section-gap);
}

.pc-hero__container {
  display: grid;
  grid-template-columns: minmax(0, 1.08fr) minmax(420px, 0.92fr);
  align-items: center;
  gap: var(--pc-space-48);
}

.pc-hero__eyebrow {
  margin: 0 0 var(--pc-space-16);
  font-size: var(--pc-font-caption);
  line-height: var(--pc-line-caption);
  letter-spacing: 0.16em;
  text-transform: uppercase;
  color: var(--pc-accent);
}

.pc-hero__title {
  margin: 0;
  font-size: var(--pc-font-display-xl);
  line-height: var(--pc-line-display-xl);
  font-weight: 700;
  letter-spacing: 0;
  max-width: 820px;
}

.pc-hero__desc {
  max-width: 720px;
  margin: var(--pc-space-24) 0 0;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.pc-hero__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-16);
  margin-top: var(--pc-space-32);
}

.pc-hero__visual {
  position: relative;
  display: grid;
  gap: var(--pc-space-24);
  min-height: 420px;
}

.hero-visual-card {
  @include pc-card-surface;

  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: flex-end;
  overflow: hidden;
  padding: var(--pc-space-32);
  color: #ffffff;
  background:
    linear-gradient(145deg, rgba(255, 255, 255, 0.1), rgba(255, 255, 255, 0)),
    linear-gradient(145deg, #182033 0%, #255a63 48%, #00ab6b 100%);
}

.hero-visual-card::before {
  content: "";
  position: absolute;
  inset: 20px;
  border: 1px solid rgba(255, 255, 255, 0.18);
  border-radius: 6px;
}

.hero-visual-card--large {
  min-height: 280px;
}

.hero-visual-card--small {
  min-height: 120px;
  width: 72%;
  margin-left: auto;
}

.hero-visual-card__title {
  font-size: 40px;
  line-height: 1.2;
  font-weight: 700;
}

.hero-visual-card__meta {
  margin-top: var(--pc-space-12);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: rgba(255, 255, 255, 0.82);
}

.pc-button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 148px;
  height: 48px;
  padding: 0 var(--pc-space-24);
  border-radius: 999px;
  border: 1px solid transparent;
  font-size: var(--pc-font-body);
  line-height: 1;
  cursor: pointer;
}

.pc-button--sm {
  min-width: 120px;
  height: 36px;
  padding: 0 14px;
  font-size: var(--pc-font-body-sm);
}

.pc-button--primary {
  background: var(--pc-accent);
  color: #ffffff;
}

.pc-button--primary:hover {
  background: var(--pc-accent-strong);
}

.pc-button--secondary {
  background: rgba(255, 255, 255, 0.74);
  border-color: rgba(13, 37, 66, 0.12);
  color: var(--pc-text-primary);
}

.intro-panel {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--pc-grid-gap);
}

.policy-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--pc-grid-gap);
}

.intro-panel__item,
.policy-card,
.feature-card,
.stats-card,
.filter-shell,
.cta-shell {
  @include pc-card-surface;
}

.intro-panel__item {
  padding: var(--pc-space-32);
}

.intro-panel__label {
  display: inline-block;
  margin-bottom: var(--pc-space-16);
  font-size: var(--pc-font-caption);
  line-height: var(--pc-line-caption);
  text-transform: uppercase;
  letter-spacing: 0.12em;
  color: var(--pc-accent);
}

.intro-panel__value {
  margin: 0;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.feature-card {
  min-height: 220px;
  padding: var(--pc-space-32);
  background: rgba(255, 255, 255, 0.94);
}

.feature-card__index {
  display: inline-block;
  margin-bottom: var(--pc-space-24);
  font-size: var(--pc-font-caption);
  line-height: var(--pc-line-caption);
  letter-spacing: 0.12em;
  color: var(--pc-accent);
}

.feature-card__title {
  margin: 0;
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
}

.policy-card {
  padding: var(--pc-space-32);
  background: rgba(255, 255, 255, 0.94);
}

.policy-card__tag {
  display: inline-flex;
  align-items: center;
  height: 28px;
  padding: 0 10px;
  border-radius: 999px;
  background: rgba(0, 171, 107, 0.1);
  color: var(--pc-accent);
  font-size: var(--pc-font-caption);
  line-height: 1;
  text-transform: uppercase;
}

.policy-card__title,
.platform-shell-card__title {
  margin: var(--pc-space-16) 0 0;
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
}

.policy-card__desc,
.platform-shell-card__desc {
  margin: var(--pc-space-16) 0 0;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.policy-card__list,
.platform-shell-card__list {
  display: grid;
  gap: var(--pc-space-8);
  margin: var(--pc-space-16) 0 0;
  padding-left: 18px;
  color: var(--pc-text-secondary);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
}

.feature-card__desc {
  margin: var(--pc-space-16) 0 0;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.pc-media-split {
  display: grid;
  grid-template-columns: minmax(0, 1.02fr) minmax(0, 0.98fr);
  gap: var(--pc-space-40);
  align-items: stretch;
}

.pc-media-split__visual,
.pc-media-split__content {
  min-width: 0;
}

.pc-media-split__canvas {
  @include pc-card-surface;

  display: flex;
  flex-direction: column;
  justify-content: flex-end;
  min-height: 520px;
  padding: var(--pc-space-40);
  color: #ffffff;
  background:
    linear-gradient(rgba(255, 255, 255, 0.12) 1px, transparent 1px),
    linear-gradient(90deg, rgba(255, 255, 255, 0.12) 1px, transparent 1px),
    linear-gradient(140deg, #182033 0%, #2a555f 48%, #00ab6b 100%);
  background-size: 28px 28px, 28px 28px, auto;
}

.pc-media-split__canvas h3 {
  margin: var(--pc-space-16) 0 0;
  max-width: 520px;
  font-size: var(--pc-font-heading-2);
  line-height: var(--pc-line-heading-2);
}

.pc-media-split__badge {
  display: inline-flex;
  width: fit-content;
  height: 34px;
  align-items: center;
  padding: 0 var(--pc-space-16);
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.14);
  font-size: var(--pc-font-body-sm);
}

.pc-media-split__content {
  display: flex;
  flex-direction: column;
  justify-content: center;
}

.pc-bullet-list {
  display: grid;
  gap: var(--pc-space-16);
  margin: 0;
  padding-left: 20px;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.media-rule-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: var(--pc-grid-gap);
}

.media-rule-card {
  @include pc-card-surface;

  overflow: hidden;
  background: rgba(255, 255, 255, 0.94);
}

.pc-media-frame {
  position: relative;
  overflow: hidden;
  border-bottom: 1px solid rgba(24, 32, 51, 0.08);
  background:
    linear-gradient(rgba(24, 32, 51, 0.04) 1px, transparent 1px),
    linear-gradient(90deg, rgba(24, 32, 51, 0.04) 1px, transparent 1px),
    #f8fafc;
  background-size: 18px 18px, 18px 18px, auto;

  img {
    width: 100%;
    height: 100%;
    display: block;
  }
}

.pc-media-frame--cover img {
  object-fit: cover;
}

.pc-media-frame--contain img,
.pc-media-frame--contain-bg img {
  object-fit: contain;
}

.pc-media-frame--hero {
  aspect-ratio: 16 / 10;
}

.pc-media-frame--card {
  aspect-ratio: 4 / 3;
}

.pc-media-frame--logo {
  aspect-ratio: 16 / 9;
  padding: var(--pc-space-24);
}

.pc-media-frame--chart {
  aspect-ratio: 16 / 9;
  padding: var(--pc-space-20);
  background:
    linear-gradient(rgba(0, 171, 107, 0.06) 1px, transparent 1px),
    linear-gradient(90deg, rgba(0, 171, 107, 0.06) 1px, transparent 1px),
    linear-gradient(180deg, #f7fbfa 0%, #eff7f4 100%);
  background-size: 20px 20px, 20px 20px, auto;
}

.pc-media-frame--avatar {
  aspect-ratio: 1 / 1;

  img {
    object-position: center top;
  }
}

.media-rule-card__body {
  padding: var(--pc-space-20);
}

.media-rule-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--pc-space-12);
}

.media-rule-card__title {
  margin: 0;
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
}

.media-rule-card__mode {
  display: inline-flex;
  align-items: center;
  height: 28px;
  padding: 0 10px;
  border-radius: 999px;
  background: rgba(0, 171, 107, 0.1);
  color: var(--pc-accent);
  font-size: var(--pc-font-caption);
  line-height: 1;
  text-transform: uppercase;
}

.media-rule-card__desc {
  margin: var(--pc-space-12) 0 0;
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-secondary);
}

.stats-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--pc-grid-gap);
}

.stats-card {
  padding: var(--pc-space-32);
}

.stats-card__value {
  display: block;
  font-size: var(--pc-font-heading-2);
  line-height: var(--pc-line-heading-2);
}

.stats-card__label {
  display: block;
  margin-top: var(--pc-space-12);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-accent);
}

.stats-card__desc {
  margin: var(--pc-space-16) 0 0;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.filter-shell {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--pc-space-24);
  padding: var(--pc-space-24);
  margin-bottom: var(--pc-space-24);
  background: rgba(255, 255, 255, 0.82);
}

.filter-chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-12);
}

.filter-chip {
  height: 40px;
  padding: 0 var(--pc-space-16);
  border-radius: 999px;
  border: 1px solid rgba(13, 37, 66, 0.12);
  background: #ffffff;
  font-size: var(--pc-font-body-sm);
  color: var(--pc-text-primary);
  cursor: pointer;
}

.filter-chip.is-active {
  border-color: transparent;
  background: var(--pc-accent);
  color: #ffffff;
}

.filter-tools {
  display: flex;
  align-items: center;
  gap: var(--pc-space-8);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
}

.filter-tools__label {
  color: var(--pc-text-muted);
}

.filter-tools__value {
  color: var(--pc-text-primary);
}

.platform-case-grid {
  display: grid;
  gap: var(--pc-grid-gap);
}

.platform-case {
  @include pc-card-surface;

  display: grid;
  grid-template-columns: minmax(300px, 360px) minmax(0, 1fr);
  overflow: hidden;
  background: rgba(255, 255, 255, 0.94);
}

.platform-case__head {
  padding: var(--pc-space-24) var(--pc-space-24) var(--pc-space-20);
  border-right: 1px solid rgba(24, 32, 51, 0.08);
  background:
    linear-gradient(rgba(24, 32, 51, 0.03) 1px, transparent 1px),
    linear-gradient(90deg, rgba(24, 32, 51, 0.03) 1px, transparent 1px),
    #fbfcfe;
  background-size: 18px 18px, 18px 18px, auto;
}

.platform-case__tag {
  display: inline-flex;
  align-items: center;
  height: 28px;
  padding: 0 10px;
  border-radius: 999px;
  background: rgba(39, 110, 241, 0.1);
  color: #276ef1;
  font-size: var(--pc-font-caption);
  line-height: 1;
  text-transform: uppercase;
}

.platform-case__title {
  margin: var(--pc-space-16) 0 0;
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
  color: var(--pc-text-primary);
}

.platform-case__desc {
  margin: var(--pc-space-12) 0 0;
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-secondary);
}

.platform-case__body {
  padding: var(--pc-space-24);
}

.platform-case__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--pc-space-16);
  margin-top: var(--pc-space-20);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-muted);
}

.platform-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--pc-space-16);
  padding: var(--pc-space-16);
  border: 1px solid rgba(24, 32, 51, 0.08);
  border-radius: var(--pc-radius-md);
  background: rgba(246, 248, 251, 0.92);
}

.platform-toolbar__chips,
.platform-toolbar__actions,
.platform-pagination,
.platform-form__actions,
.platform-side-actions,
.platform-empty__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-8);
}

.platform-chip,
.platform-search,
.platform-page,
.platform-action,
.platform-secondary-action,
.platform-tabs__item {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 999px;
  font-size: var(--pc-font-body-sm);
  line-height: 1;
}

.platform-chip,
.platform-page,
.platform-tabs__item,
.platform-secondary-action {
  height: 34px;
  padding: 0 14px;
  border: 1px solid rgba(24, 32, 51, 0.1);
  background: #ffffff;
  color: var(--pc-text-secondary);
}

.platform-search {
  height: 38px;
  min-width: 220px;
  justify-content: flex-start;
  padding: 0 16px;
  border: 1px solid rgba(24, 32, 51, 0.1);
  background: #ffffff;
  color: var(--pc-text-muted);
}

.platform-action {
  height: 38px;
  padding: 0 16px;
  border: 1px solid transparent;
  background: var(--pc-accent);
  color: #ffffff;
}

.platform-secondary-action {
  cursor: pointer;
}

.platform-page.is-active,
.platform-tabs__item.is-active {
  border-color: transparent;
  background: rgba(0, 171, 107, 0.14);
  color: var(--pc-accent);
}

.platform-table {
  margin-top: var(--pc-space-16);
  overflow: hidden;
  border: 1px solid rgba(24, 32, 51, 0.08);
  border-radius: var(--pc-radius-md);
  background: #ffffff;
}

.platform-table__row {
  display: grid;
  grid-template-columns: 1.5fr 0.8fr 1fr 0.9fr 1fr;
  gap: var(--pc-space-16);
  padding: 14px 16px;
  border-top: 1px solid rgba(24, 32, 51, 0.08);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-secondary);
}

.platform-table__row:first-child {
  border-top: 0;
}

.platform-table__row--head {
  background: rgba(24, 32, 51, 0.04);
  color: var(--pc-text-primary);
  font-weight: 600;
}

.platform-status {
  display: inline-block;
  width: 8px;
  height: 8px;
  margin-right: 8px;
  border-radius: 999px;
  background: rgba(24, 32, 51, 0.24);
}

.platform-status.is-pending {
  background: #d89500;
}

.platform-status.is-success {
  background: #00ab6b;
}

.platform-status.is-danger {
  background: #dd5f54;
}

.platform-form {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--pc-space-16) var(--pc-space-24);
}

.platform-form__item {
  display: grid;
  grid-template-columns: 96px minmax(0, 1fr);
  gap: var(--pc-space-12);
  align-items: start;
}

.platform-form__label {
  padding-top: 10px;
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-muted);
}

.platform-form__control {
  display: grid;
  gap: var(--pc-space-8);
}

.platform-input {
  display: flex;
  align-items: center;
  min-height: 42px;
  padding: 0 14px;
  border: 1px solid rgba(24, 32, 51, 0.1);
  border-radius: var(--pc-radius-md);
  background: #ffffff;
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-primary);
}

.platform-form__tip {
  color: var(--pc-text-muted);
  font-size: var(--pc-font-caption);
  line-height: var(--pc-line-caption);
}

.platform-detail-rail {
  display: grid;
  grid-template-columns: minmax(0, 1.2fr) minmax(260px, 0.8fr);
  gap: var(--pc-space-20);
}

.platform-detail-rail__main,
.platform-side-card,
.platform-empty {
  border: 1px solid rgba(24, 32, 51, 0.08);
  border-radius: var(--pc-radius-md);
  background: #ffffff;
}

.platform-detail-rail__main {
  padding: var(--pc-space-24);
}

.platform-detail-block + .platform-detail-block {
  margin-top: var(--pc-space-20);
  padding-top: var(--pc-space-20);
  border-top: 1px solid rgba(24, 32, 51, 0.08);
}

.platform-detail-block h4,
.platform-side-card h4 {
  margin: 0;
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
  color: var(--pc-text-primary);
}

.platform-detail-block p {
  margin: var(--pc-space-12) 0 0;
  color: var(--pc-text-secondary);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
}

.platform-detail-rail__side {
  display: grid;
  gap: var(--pc-space-16);
}

.platform-side-card {
  padding: var(--pc-space-20);
}

.platform-meta-row {
  display: flex;
  justify-content: space-between;
  gap: var(--pc-space-12);
  margin-top: var(--pc-space-12);
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-secondary);
}

.platform-meta-row strong {
  color: var(--pc-text-primary);
  font-weight: 600;
}

.platform-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-8);
}

.platform-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  margin-top: var(--pc-space-16);
  padding: var(--pc-space-32);
  text-align: center;
}

.platform-empty__icon {
  width: 72px;
  height: 72px;
  border-radius: 22px;
  background:
    linear-gradient(rgba(24, 32, 51, 0.08) 1px, transparent 1px),
    linear-gradient(90deg, rgba(24, 32, 51, 0.08) 1px, transparent 1px),
    linear-gradient(145deg, rgba(0, 171, 107, 0.14), rgba(39, 110, 241, 0.08));
  background-size: 16px 16px, 16px 16px, auto;
}

.platform-empty__title {
  margin-top: var(--pc-space-20);
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
  color: var(--pc-text-primary);
}

.platform-empty__desc {
  max-width: 420px;
  margin: var(--pc-space-12) 0 0;
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-secondary);
}

.platform-empty__actions {
  margin-top: var(--pc-space-20);
}

.cta-shell {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--pc-space-32);
  padding: var(--pc-space-40);
  background:
    linear-gradient(90deg, rgba(0, 171, 107, 0.1), transparent 52%),
    #ffffff;
}

.cta-shell__content {
  max-width: 780px;
}

.cta-shell__eyebrow {
  margin: 0 0 var(--pc-space-12);
  font-size: var(--pc-font-caption);
  line-height: var(--pc-line-caption);
  text-transform: uppercase;
  letter-spacing: 0.12em;
  color: var(--pc-accent);
}

.cta-shell__title {
  margin: 0;
  font-size: var(--pc-font-heading-2);
  line-height: var(--pc-line-heading-2);
}

.cta-shell__desc {
  margin: var(--pc-space-16) 0 0;
  font-size: var(--pc-font-body);
  line-height: var(--pc-line-body);
  color: var(--pc-text-secondary);
}

.cta-shell__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--pc-space-16);
}

.pc-site-footer {
  padding: var(--pc-section-gap) 0 var(--pc-space-40);
  background: linear-gradient(180deg, rgba(24, 32, 51, 0.02), rgba(24, 32, 51, 0.06));
}

.pc-site-footer__main {
  display: grid;
  grid-template-columns: 1.5fr 1fr 1fr 1.2fr;
  gap: var(--pc-space-24);
  padding: var(--pc-space-32);
  border: 1px solid rgba(24, 32, 51, 0.08);
  border-radius: var(--pc-radius-lg);
  background: rgba(255, 255, 255, 0.9);
}

.pc-site-footer__brand-block strong,
.pc-site-footer__col h3 {
  display: block;
  margin: 0 0 var(--pc-space-12);
  font-size: var(--pc-font-title);
  line-height: var(--pc-line-title);
}

.pc-site-footer__brand-block p,
.pc-site-footer__col p,
.pc-site-footer__col a,
.pc-site-footer__meta {
  font-size: var(--pc-font-body-sm);
  line-height: var(--pc-line-body-sm);
  color: var(--pc-text-secondary);
}

.pc-site-footer__brand-block p {
  margin: 0;
}

.pc-site-footer__col {
  display: flex;
  flex-direction: column;
  gap: var(--pc-space-12);
}

.pc-site-footer__col a {
  text-decoration: none;
}

.pc-site-footer__meta {
  display: flex;
  justify-content: space-between;
  gap: var(--pc-space-16);
  padding: var(--pc-space-20) var(--pc-space-4) 0;
}

@include pc-breakpoint("pc-1440") {
  .pc-page {
    --pc-page-gutter: 72px;
    --pc-content-width: 1296px;
    --pc-section-gap: 64px;
    --pc-grid-gap: 20px;
    --pc-resource-columns: 4;
    --pc-feature-columns: 3;
    --pc-font-display-xl: 58px;
    --pc-line-display-xl: 68px;
    --pc-font-heading-2: 30px;
    --pc-line-heading-2: 40px;
    --pc-font-title: 18px;
    --pc-line-title: 28px;
    --pc-font-body: 15px;
    --pc-line-body: 24px;
    --pc-font-body-sm: 13px;
    --pc-line-body-sm: 20px;
    --pc-font-caption: 11px;
    --pc-line-caption: 18px;
  }

  .pc-hero__container,
  .pc-media-split {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  }

  .intro-panel,
  .policy-grid,
  .stats-grid,
  .pc-site-footer__main {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .media-rule-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }

  .policy-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .platform-form,
  .platform-detail-rail {
    grid-template-columns: minmax(0, 1fr);
  }

  .platform-table__row {
    grid-template-columns: 1.4fr 0.8fr 0.9fr 0.9fr 1fr;
  }
}

@include pc-breakpoint("pc-1600") {
  .pc-page {
    --pc-page-gutter: 80px;
    --pc-content-width: 1440px;
    --pc-section-gap: 72px;
    --pc-grid-gap: 22px;
    --pc-resource-columns: 4;
    --pc-feature-columns: 3;
    --pc-font-display-xl: 60px;
    --pc-line-display-xl: 72px;
    --pc-font-heading-2: 31px;
    --pc-line-heading-2: 41px;
    --pc-font-title: 19px;
    --pc-line-title: 29px;
    --pc-font-body: 15px;
    --pc-line-body: 24px;
    --pc-font-body-sm: 14px;
    --pc-line-body-sm: 22px;
    --pc-font-caption: 12px;
    --pc-line-caption: 18px;
  }

  .pc-hero__container,
  .pc-media-split {
    grid-template-columns: minmax(0, 1.02fr) minmax(0, 0.98fr);
  }

  .media-rule-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }

  .policy-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .platform-form,
  .platform-detail-rail {
    grid-template-columns: minmax(0, 1fr);
  }
}

@include pc-breakpoint("pc-1920") {
  .pc-page {
    --pc-page-gutter: 96px;
    --pc-content-width: 1728px;
    --pc-section-gap: 80px;
    --pc-grid-gap: 24px;
    --pc-resource-columns: 5;
    --pc-feature-columns: 4;
  }
}

@include pc-breakpoint("pc-2560") {
  .pc-page {
    --pc-page-gutter: 120px;
    --pc-content-width: 2240px;
    --pc-section-gap: 88px;
    --pc-grid-gap: 28px;
    --pc-resource-columns: 6;
    --pc-feature-columns: 5;
    --pc-font-display-xl: 72px;
    --pc-line-display-xl: 84px;
    --pc-font-heading-2: 36px;
    --pc-line-heading-2: 46px;
    --pc-font-title: 22px;
    --pc-line-title: 32px;
    --pc-font-body: 18px;
    --pc-line-body: 28px;
    --pc-font-body-sm: 15px;
    --pc-line-body-sm: 23px;
    --pc-font-caption: 12px;
    --pc-line-caption: 19px;
  }

  .pc-media-split {
    gap: var(--pc-space-48);
  }

  .media-rule-grid {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}

@include pc-breakpoint("pc-3200") {
  .pc-page {
    --pc-page-gutter: 160px;
    --pc-content-width: 2880px;
    --pc-section-gap: 96px;
    --pc-grid-gap: 32px;
    --pc-resource-columns: 7;
    --pc-feature-columns: 5;
    --pc-font-display-xl: 80px;
    --pc-line-display-xl: 92px;
    --pc-font-heading-2: 40px;
    --pc-line-heading-2: 50px;
    --pc-font-title: 23px;
    --pc-line-title: 33px;
    --pc-font-body: 20px;
    --pc-line-body: 30px;
    --pc-font-body-sm: 16px;
    --pc-line-body-sm: 24px;
    --pc-font-caption: 13px;
    --pc-line-caption: 20px;
  }

  .media-rule-grid {
    grid-template-columns: repeat(5, minmax(0, 1fr));
  }
}

@include pc-breakpoint("pc-3840") {
  .pc-page {
    --pc-page-gutter: 192px;
    --pc-content-width: 3456px;
    --pc-section-gap: 104px;
    --pc-grid-gap: 32px;
    --pc-resource-columns: 7;
    --pc-feature-columns: 5;
    --pc-font-display-xl: 90px;
    --pc-line-display-xl: 104px;
    --pc-font-heading-2: 44px;
    --pc-line-heading-2: 56px;
    --pc-font-title: 24px;
    --pc-line-title: 34px;
    --pc-font-body: 22px;
    --pc-line-body: 34px;
    --pc-font-body-sm: 16px;
    --pc-line-body-sm: 24px;
    --pc-font-caption: 13px;
    --pc-line-caption: 20px;
  }
}
</style>
