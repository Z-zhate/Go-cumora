# 热搜源速查（hot-sources）

五个接口全部 `GET https://v2.xxapi.cn/api/<name>`，**鉴权走请求头 `key: <XXAPI_KEY>`**。
统一外层信封 `{code,msg,data,request_id}`，成功 `code=200`。

> ⚠️ **唯一的坑**：query 形式（`?key=`）只对免费档的 4 个接口生效，
> `tiebahot` 用 query 会返回 `code:-8 请携带Key`。所以 `hot.sh` 一律用 `-H "key: ..."`。

| name | data 类型 | 元素字段 | 条数 | 归一化映射 |
|---|---|---|---|---|
| `weibohot` | list[obj] | `index,title,hot,url` | 51 | `rank=index, title=title, heat=hot, url=url, desc=""` |
| `baiduhot` | list[obj] | `index,title,desc,hot,img,url`（**`desc` 自带摘要**） | 51 | `rank=index, title=title, heat=hot, url=url, desc=desc` |
| `bilibilihot` | list[str] | 纯标题字符串，无热度无链接 | 50 | `rank=<下标+1>, title=<字符串>, heat="", url="", desc=""` |
| `douyinhot` | list[obj] | `position,word,hot_value,event_time,…` | 45 | `rank=position, title=word, heat=<hot_value>, url="", desc=""` |
| `tiebahot` | list[obj] | `idx_num,topic_name,topic_desc,abstract,discuss_num,topic_url,…` | 29 | `rank=idx_num, title=topic_name, heat=<discuss_num>, url=topic_url, desc=topic_desc`（空时回退 `abstract`） |

**热度是字符串**：微博/百度是 `"306万"`，抖音是整数 `12237451`，B 站是空。
归一化后一律字符串，只用于**展示**与排序参考，**不做数值比较**。

## 错误码

| code | msg | 含义 | 处理 |
|---|---|---|---|
| `200` | 数据请求成功 | 正常 | — |
| `-8` | 请携带Key | 没带请求头 `key` | 检查 `XXAPI_KEY` 与 header 写法 |
| `-11` | 该接口需绑定手机号后才可使用 | 账号档位不足 | **如实上报**，不得伪装成「无结果」 |

其余同系列接口（`toutiaohot / doubanhot / zhihuhot / kuaishouhot / hupuhot / acfunhot`）
当前档位均为 `-11`，不在本技能范围内，不实现。

## hot.sh 失败约定

逐源失败**不致命**：stderr 输出 `HOT_SOURCE_ERROR <source> <code|http_N|unreachable> <msg>`
并继续跑其它源；至少一个源成功则 exit 0，全部失败才 exit 2
（stderr 另有一行 `HOT_ALL_SOURCES_FAILED`）。

因此某源报错时，第 1 段仍可用其余源出候选，**不得**因为一个源挂了就整段停摆。
