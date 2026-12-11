# 无纸化检验台账 v2 — API 契约

修订日期为 2026-12-01。接口依据[需求](requirements.md)、[系统设计](design.md)、[公共设计](common-design.md)及[字段目录](fields.md)。表单、订单批次及检验追溯的验收范围见[阶段计划](order-batch-registration-plan.md)。

## 1. 协议与通用约定

### 1.1 路径、认证和包装

所有下文相对路径均加 `/api/v2`。`POST /auth/login` 公开；其余相对路径需登录。`GET /healthz` 与 `GET /` 公开且不加前缀。未定义的路径返回 404，无未版本化业务路径别名。

JSON 使用 UTF-8、snake_case。请求 `Content-Type: application/json`。成功响应：

```json
{"code":"ok","message":"","data":{}}
```

失败响应不包含成功 data：

```json
{"code":"conflict","message":"数据已被修改，请刷新核对","details":{"reason":"version_conflict","entity_id":"sub-a","current_version":3}}
```

| HTTP | code                    | 使用范围                                                          |
| ---- | ----------------------- | ----------------------------------------------------------------- |
| 200  | ok                      | 查询、修改、动作、共享目录按键维护                                |
| 201  | ok                      | 新建表单、订单批次、组、单据、用户，批量新建                              |
| 400  | bad_request             | 非法 JSON/类型、未知字段、未知/重复查询参数、缺控制字段、非法分页 |
| 401  | unauthorized            | 未登录、会话过期/撤销、停用账户、登录失败                         |
| 403  | forbidden               | 非管理员管理账户、只读账户填报、工序或检验类型越权写入            |
| 404  | not_found               | 资源不存在、版本不属于指定单据、未定义路径                        |
| 409  | conflict                | 版本、身份、占用、状态或幂等冲突                                  |
| 422  | validation_failed       | 非负整数、规范日期、计量单位、抽检 LOSS 等值域/业务约束不满足     |
| 500  | internal_error          | 未分类服务异常，不返回 SQL/堆栈/凭据                              |
| 503  | temporarily_unavailable | 存储不可用或有界锁等待耗尽                                        |

Cookie 默认 sid、HttpOnly、Path=/、SameSite=Lax，HTTPS 使用 Secure；也可提交 `Authorization: Bearer <token>`。两种凭据都存在且不同返回 400 credentials_conflict，相同视为一个凭据；无效 Bearer 不回退其他 Cookie。Cookie 浏览器请求携带 credentials，写请求 Origin 必须在允许来源内。Bearer 调用不依赖 Cookie。

响应头 `X-Request-Id` 用于排障，不代替幂等键。错误按 code 和 details.reason 判断，不解析中文 message。布尔查询参数只接受 true/false；对象可空字段明确返回 null，数组空返回 []，不得把数组编码成 JSON 字符串。

### 1.2 分页、参数与排序

所有声明分页的接口使用 page（默认1，正整数）、page_size（默认20，1–100）。非法/越界返回400，不静默回退。响应 data 含 items、total、page、page_size；total 为完整筛选范围条数。目录查询为非分页 items/total，除非端点另有说明。

参数不得重复，group_by 使用单个逗号分隔字符串。未知字段或查询参数返回 400 并指出 path 或 parameter，查询串格式错误也返回 400。GET 请求正文返回 400。字段表中的省略表示默认或保持，null 只在明确可空处允许。

列表默认按 created_at DESC,id DESC。内容版本按 revision_no DESC，审计按 event_id DESC，目录按 sort_no ASC,code ASC。统计分组按维度值稳定升序，null 排最后。客户端不能传任意 SQL sort 表达式。台账与参考图号的 keyword 是按原大小写的文字包含匹配，不解释为通配表达式，两库语义一致。

### 1.3 写入幂等与并发

表单、订单批次、工序组、检验单、合格率目标和人员候选的写请求携带调用方生成的非空 `X-Idempotency-Key`。作用域为系统用户，默认成功结果保留 24 小时。每个键仅用于同一方法、实际路径、查询参数和原始请求体。

指纹绑定方法、实际路径、查询参数、原始 UTF-8 正文和当前账户类型。同键同指纹回放首次成功 HTTP/正文并返回 `X-Idempotent-Replay: true`；同键不同请求409 idempotency_key_reused。并发原键等待后回放或返回409 request_in_progress；503/断线可原键原文重试。非2xx不缓存成功结果，修改请求内容使用新键。

回放前重新认证并在写事务内检查当前账户的只读标记。回放成功结果先于 expected_version 检查。只读标记、管理员标记、工序分配或账户类型变更会撤销会话并清除幂等结果。幂等 TTL 到期后按新请求校验，仍须业务防重，不能把 TTL 当永久防重。

修改已有组/单必须传正文 expected_version（正整数），不匹配409 version_conflict。version 是对象令牌，保存和取消都会推进；revision_no 只在内容保存时推进。单据从1开始，新建即内容版本1，没有发布步骤。

用户、字典及样品缓存维护不适用本节领域幂等/对象版本协议；PATCH 的输入语义由各端点明示。批量单据新建整批一个事务，键属于整个请求。

### 1.4 日期与数值

| 类型        | 输入                           | 输出与规则                                              |
| ----------- | ------------------------------ | ------------------------------------------------------- |
| date        | 2026-11-05                     | 真实公历 YYYY-MM-DD，年份0001–9999；只有日期不补造时间 |
| instant     | 2026-11-05T09:30:00+08:00 或 Z | 规范 UTC 秒精度，如2026-11-05T01:30:00Z                 |
| quantity    | 非负 JSON 整数或 null          | null 未知，0 明确零；不收字符串/小数/负数               |
| version/seq | 正整数                         | 系统版本令牌/行号；不得使用小数                         |

quantity 最大9007199254740991，单值和聚合必须精确；聚合超出该安全整数范围返回422 quantity_overflow，不截断或转浮点。所有数量按“片”计。

同事件 *_date 与 *_at 至多一个非空，均空表示未知；PATCH 切换精度须显式清旧字段。非法日期、自由日期文字、无时区时点、小数秒均422。后端独立验证，不保存/返回日期原文。

业务日从 paper_inspected_date 取得，或由 paper_inspected_at 按 Asia/Shanghai 归日。date_basis=inspection_day 的 from/to 为包含首尾的日期；created_at 的 from/to 为时点区间[from,to)。系统时间不代替缺失业务日。起止逆序422；系统相等边界为空范围，日期相等表示一天。

### 1.5 常见 reason

| reason                                       | HTTP | 含义/关键 details                                 |
| -------------------------------------------- | ---- | ------------------------------------------------- |
| inspection_kind_forbidden                    | 403  | 目标类型与当前账户不同；expected_kind/target_kind |
| batch_no_read_only                           | 400  | 写请求携带了只读 `batch_no`，返回 path |
| admin_required                               | 403  | 登记、目标和候选配置须由管理员维护 |
| read_only                                    | 403  | 当前账户的填报只读标记已启用                      |
| form_registration_exists                    | 409  | 表单号冲突，返回 form_registration_id 和 shared_form_no |
| pass_rate_target_exists                      | 409  | 同工序同类型已配置相同成员集合，返回 target_id     |
| operation_group_exists                       | 409  | operation_group_id                                |
| previous_operation_required                  | 409  | 正常检验须先建立或填报该批路线规定的前序，返回前序工序 ID、名称及已有组 ID |
| normal_route_not_configured                  | 409  | 启用的 ARC 分流目录缺少所需工序 |
| manual_short_close_requires_predecessor / manual_short_close_not_available | 409 | 手动关闭适用于前序最终合格数确认后的后序少收料 |
| manual_reopen_requires_manual_close / operation_completion_not_applicable | 409 | 仅手动关闭的正常组可手动开放，抽检按照工序标签填报 |
| operation_group_closed                       | 409  | operation_group_id                                |
| group_state_conflict                         | 409  | 已处于目标状态                                    |
| version_conflict                             | 409  | entity_id、current_version                        |
| submission_cancelled                         | 409  | 取消单不可修改/重复取消                           |
| idempotency_key_reused / request_in_progress | 409  | 幂等键重用/处理中                                 |
| invalid_measurement_unit                     | 422  | path；只允许“片”或其固定ID                      |
| invalid_person_format                       | 422  | 人名须用半角空格分隔，返回 path |
| operation_outside_normal_route              | 422  | 所选工序未列入该生产批的正常路线 |
| sampling_loss_forbidden                      | 422  | path；抽检不能填写LOSS                            |
| form_registration_required                   | 422  | 需要关联订单批次下的工序组                |
| form_registration_mismatch                   | 422  | 提交资料与登记不一致，返回 path 和 form_registration_id |
| invalid_sample_type                          | 422  | 样品类型 ID 须来自完整图纸目录                    |
| form_total_below_allocated_qty               | 422  | 表单总量低于当前已分配量，返回拟议总量和已分配量 |
| order_batch_exceeds_remaining_qty             | 422  | 新增或改量超过表单配额，返回拟议批次量、已分配量及剩余量 |
| total_qty_exceeds_order_batch_qty             | 422  | 正常工序累计检验总数超过订单批次数量，返回订单、累计量及工序范围 |
| total_qty_exceeds_previous_operation_qualified_qty | 422 | 正常检验累计总数超过前序已提交的有效合格数，ARC 后两支路按合计校验 |
| history_unavailable                          | 422  | history_started_at                                |
| invalid_history_boundary                     | 422  | 非完整事务边界、上界不属于截止视图                |

## 2. 对象与内容结构

### 2.1 核心响应对象

| 名称           | 字段                                                                                                                                                                             |
| -------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| User           | id,username,display_name,employee_no,department,operation_id,operation_ids,is_admin,is_read_only,account_type,status,created_at,updated_at                                          |
| FormRegistration | form_registration_id,shared_form_no,sample_type_id,sample_type_seq_no,sample_identity,sample_raw,sample_project,sample_model,sample_spec,sample_size,sample_side,form_total_qty,allocated_qty,remaining_qty,allocation_status,version,created_by,created_at |
| ProductLot     | order_batch_id,form_registration_id,order_batch_no,order_batch_qty,version,created_by,created_at 和表单的表单号及共享样品资料 |
| OperationGroup | id,product_lot_id,operation_id,operation_code,operation_label,inspection_kind,template_version,reporting_state,close_kind?,version,created_by,created_at |
| Submission     | id,operation_group_id,batch_no,batch_no_source,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at,cancelled_by,cancelled_at,cancel_reason |
| Revision       | id,submission_id,revision_no,base_revision_id,template_version,content_schema_version,content,defect_labels,saved_by,saved_actor_name,saved_at,reason                            |

User 返回兼容字段 `operation_id`、已分配工序列表 `operation_ids` 和布尔字段 `is_read_only`。登录、`/auth/me` 和用户管理接口均返回这些字段。`is_read_only` 为 `false` 时，普通账户按 `operation_ids` 获得填报权限，管理员可跨工序填报。employee_no/department 可空；account_type=NORMAL/SAMPLING，status=active/disabled。密码、密码哈希、token 哈希不返回。department 是用户部门，不能放“片”的计量单位ID。

Submission 的状态为 `ACTIVE` 或 `CANCELLED`。工序组 ID 和取消元信息可空。自动批次号为十进制字符串，来源为 `AUTO`。历史标签的来源为 `LEGACY`，原标签可空或重复。Revision 创建即生效，首版的 `base_revision_id` 为 null。新保存采用当前模板，各历史版按自身模板与字段结构解释。

### 2.2 Revision.content

| 字段                                                                           | 类型              | 省略/空值语义                                                                      |
| ------------------------------------------------------------------------------ | ----------------- | ---------------------------------------------------------------------------------- |
| paper_unit_id / paper_unit_text                                                | string/null       | 单位ID/文字，合法值仅固定“片”项，详见2.3                                         |
| paper_submitter / paper_inspector / paper_machine_operator / paper_handover_by | string/null       | 纸面人员，不是系统用户ID                                                           |
| paper_submitted_date / paper_submitted_at                                      | date/instant/null | 送检事件精度互斥                                                                   |
| paper_inspected_date / paper_inspected_at                                      | date/instant/null | 检验事件精度互斥                                                                   |
| machine_no                                                                     | string/null       | 当前检验批次的机台                                                                 |
| shared_form_no / sample_type_id / sample_identity                              | string/null       | 共享表单号、完整样品类型 ID 与图纸原文                                             |
| sample_raw                                                                     | string/null       | 登记保存的样品原文                                                                 |
| sample_project / sample_model / sample_spec / sample_size / sample_side        | string/null       | 登记项目及目录提供的结构化字段                                                     |
| counts                                                                         | object            | 表头total_qty/qualified_qty/defect_qty，每项quantity；三项正式数量及良率的唯一来源 |
| lines                                                                          | array             | 每行seq、total_qty、qualified_qty、defect_qty、defects、remark                     |
| quantity_changes                                                               | array             | 每项kind、direction、quantity、reason、occurred_date、occurred_at                  |
| remark                                                                         | string/null       | 单据备注                                                                           |

新建省略可空表头字段视为 null，省略数组为 `[]`，省略 counts 为三项 null。正式保存时后端由订单批次关联的表单写入表单号和样品资料。旧单归组时，以登记资料作为新版本的样品信息，旧版仍可查询。当前详情的同名字段随登记更新，修订接口返回各次保存时的字段值。

PATCH 的 patch 对象递归合并：不传保持；标量null清未知；counts:null清三项，counts:{}不改；lines/quantity_changes不传保持、[]清空、null报400。数组元素作为完整新行，不继承旧seq或条目ID。defects为嵌套类别/表面对象；行内省略格、类别或defects为未知格集合，不是零；defects:null视为全未知。只读条目ID不能写入。

只读派生：pass_rate、pass_rate_reason、line_totals、count_differences、is_complete、missing_fields、paper_submitted_day、paper_inspected_day。只读派生值放详情 derived，不能写入 content；客户端传只读字段400。不提供 declared_counts 或纸面数量声明的独立原始值字段；请求在任何位置携带未定义的声明字段，按未知字段400，不保存或回显。

counts按表头显式填报，lines中的三项计数仅用于核对。新建只填lines而省略counts时，表头三项仍为null；PATCH只改lines或清空明细时，counts保持原值；显式counts:null清为空后，不得从明细补回。单据详情、通用统计、工作量及两种报告的三项数量和良率都遵守同一来源。明细缺陷统计仍直接使用defects格子，数量变化独立统计。

derived.line_totals固定含total_qty/qualified_qty/defect_qty。每项为 `{value,known_sum,unknown_count,complete}`，unknown_count按未填该项的明细行数计；存在至少一行且该项全已知时complete=true、value=known_sum，否则complete=false、value=null。无明细时known_sum=0、unknown_count=0、complete=false、value=null，不能把空明细解释为已核对的零。这是单据内行合计，区别于8.2按单据计未知数的统计单元。

derived.count_differences同样固定含三项键，每项 `{header_value,line_value,difference,comparable}`。只有表头该项非null且行合计完整时comparable=true，difference=header_value-line_value；否则comparable=false、difference=null，已知的header_value/line_value仍各自保留。可比且difference非零时返回line_counts_differ警告，保存和表头统计值保持不变。

`lines[].seq` 必须为版本内唯一的正安全整数，重复返回 422 `duplicate_line_seq`。缺陷键使用该工序已启用的 `code`，数量格为 `concave`、`convex`、`both`。更正允许修改同一明细行已保存的停用或取消分配的缺陷。新增该类编码返回 422 `defect_not_assigned`，附缺陷编码、工序 ID 和路径。响应在修订的 `defect_labels` 提供当时适用的编码与名称映射，有缺陷目录信息时返回该字段。

数量变化kind=LOSS/ADJUSTMENT/OTHER，direction=DECREASE/INCREASE/UNKNOWN；LOSS只能DECREASE且SAMPLING禁止LOSS。quantity可null，reason非空白必填；日期互斥，可均未知。修订数组完整替换，服务端生成条目id，只属于该版本。响应中的quantity_changes每项额外含只读id；它来自该版本的存储条目，不是可编辑内容，不写入content_json或改变已保存schema定义。请求携带id按未知字段400拒绝，原键重试保留原条目id。

### 2.3 计量单位

`GET /units` 返回固定一项，code=PIECE、name=片，带稳定ID。前端固定传“片”或该ID，服务端仍独立校验。未传、显式null可以保存并提示缺项；其他字符串（含部门、个、片外空格）、无效ID或不匹配组合422 invalid_measurement_unit。

新建只给合法ID时可解析出paper_unit_text=片；只给文字片不要求反查ID。PATCH更新任一单位字段后，以合并结果检查；清为未知需同时清掉仍有值的另一字段，避免仍由另一字段满足单位。单位显示文字不得来自用户department。单位目录不提供新增其他计量单位入口。

### 2.4 完整度与提示

`derived.is_complete` 等于 missing_fields 是否为空。missing_fields 为有序字符串数组：operation_id（未归组）、paper_unit（ID和文字均无合法单位）、paper_inspector（空白）、sample_raw（空白）、lines（无行），只含缺失项。

issues元素为 `{code,severity,path,message}`，severity固定warning。资料完整、可计算良率、数量平衡互相独立。下列提示不阻断保存：

| code                   | 条件                                                                 |
| ---------------------- | -------------------------------------------------------------------- |
| missing_information    | 上述资料缺项，每项一个path                                           |
| counts_unbalanced      | 三项已知且qualified+defect不等于total                                |
| quantity_exceeds_total | 已知单项/缺陷格超过可比的检验量                                      |
| defect_counts_overlap  | 缺陷子项合计与不合格量不同；可能重复计入，不能强制相等               |
| line_counts_differ     | 表头和完整可比行合计不同，path定位counts对应项，表头仍为正式统计来源 |
| sample_project_missing | 项目缺失，但不加入五项missing_fields                                 |
| paper_time_in_future   | 纸面日期/时点在业务当前日/时点之后                                   |
| paper_time_order       | 送检与检验时间在同精度可比较且顺序可疑                               |

参考不匹配及token未知由解析结果返回，不强制每次保存重复解析。无 enforce=warn/strict 模式切换，非法值不能降为提示。

### 2.5 详情结果 Detail

所有单据详情与保存成功 data 均含 `submission`、`current_revision`、`derived` 和 `issues`。已归组的详情还含订单批次对象 `product_lot`。单据 GET 列表和详情提供当前 `operation_group` 摘要，并以当前登记投影样品字段。`current_revision.id` 指向实际保存的内容版本。历史工序组中的详情使用对应时点的登记。

以下示例展示字段结构 `4` 保存的历史修订。

```json
{
  "product_lot": {
    "order_batch_id": "batch-a",
    "form_registration_id": "form-a",
    "order_batch_no": "1",
    "shared_form_no": "QS-001",
    "sample_type_id": "sample-type-05",
    "sample_type_seq_no": "05",
    "sample_identity": "S1 - MD - R - VID2 - MONOC & BINOC",
    "sample_raw": null,
    "sample_project": "M2",
    "sample_model": "VID2",
    "sample_spec": "S1",
    "sample_size": "MD",
    "sample_side": "R",
    "order_batch_qty": 100,
    "version": 1,
    "created_by": "admin-a",
    "created_at": "2026-11-05T00:50:00Z"
  },
  "operation_group": {
    "id": "group-a",
    "operation_id": "op-arc",
    "operation_code": "ARC镀膜",
    "operation_label": "ARC镀膜",
    "inspection_kind": "NORMAL",
    "reporting_state": "OPEN"
  },
  "submission": {
    "id": "sub-a",
    "operation_group_id": "group-a",
    "batch_no": "1",
    "batch_no_source": "AUTO",
    "inspection_kind": "NORMAL",
    "state": "ACTIVE",
    "version": 1,
    "current_revision_id": "rev-a1",
    "created_by": "user-a",
    "created_at": "2026-11-05T01:00:00Z",
    "last_saved_by": "user-a",
    "last_saved_at": "2026-11-05T01:00:00Z",
    "cancelled_by": null,
    "cancelled_at": null,
    "cancel_reason": null
  },
  "current_revision": {
    "id": "rev-a1",
    "submission_id": "sub-a",
    "revision_no": 1,
    "base_revision_id": null,
    "template_version": "general-3",
    "content_schema_version": "4",
    "content": {
      "paper_unit_id": null,
      "paper_unit_text": null,
      "paper_submitter": null,
      "paper_inspector": null,
      "paper_machine_operator": null,
      "paper_handover_by": null,
      "paper_submitted_date": null,
      "paper_submitted_at": null,
      "paper_inspected_date": null,
      "paper_inspected_at": null,
      "machine_no": null,
      "shift": null,
      "shared_form_no": "QS-001",
      "sample_type_id": "sample-type-05",
      "sample_identity": "S1 - MD - R - VID2 - MONOC & BINOC",
      "sample_raw": null,
      "sample_project": "M2",
      "sample_model": "VID2",
      "sample_spec": "S1",
      "sample_size": "MD",
      "sample_side": "R",
      "remark": null,
      "counts": {
        "total_qty": 100,
        "qualified_qty": 96,
        "defect_qty": 4
      },
      "lines": [],
      "quantity_changes": []
    },
    "saved_by": "user-a",
    "saved_actor_name": "录入员",
    "saved_at": "2026-11-05T01:00:00Z",
    "reason": null
  },
  "derived": {
    "pass_rate": 96.0,
    "pass_rate_reason": null,
    "line_totals": {
      "total_qty": {
        "value": null,
        "known_sum": 0,
        "unknown_count": 0,
        "complete": false
      },
      "qualified_qty": {
        "value": null,
        "known_sum": 0,
        "unknown_count": 0,
        "complete": false
      },
      "defect_qty": {
        "value": null,
        "known_sum": 0,
        "unknown_count": 0,
        "complete": false
      }
    },
    "count_differences": {
      "total_qty": {
        "header_value": 100,
        "line_value": null,
        "difference": null,
        "comparable": false
      },
      "qualified_qty": {
        "header_value": 96,
        "line_value": null,
        "difference": null,
        "comparable": false
      },
      "defect_qty": {
        "header_value": 4,
        "line_value": null,
        "difference": null,
        "comparable": false
      }
    },
    "is_complete": false,
    "missing_fields": [
      "paper_unit",
      "paper_inspector",
      "sample_raw",
      "lines"
    ],
    "paper_submitted_day": null,
    "paper_inspected_day": null
  },
  "issues": [
    {
      "code": "missing_information",
      "severity": "warning",
      "path": "paper_unit",
      "message": "请补充计量单位"
    },
    {
      "code": "missing_information",
      "severity": "warning",
      "path": "paper_inspector",
      "message": "请补充检验人"
    },
    {
      "code": "missing_information",
      "severity": "warning",
      "path": "sample_raw",
      "message": "请补充样品原文"
    },
    {
      "code": "missing_information",
      "severity": "warning",
      "path": "lines",
      "message": "请补充明细"
    }
  ]
}
```

上例表头计数完整而明细为空，良率仍按表头计算；行合计及差异不可比较。issues按2.4返回实际缺项提示。取消单仍返回最后内容，统计资格为无效。

## 3. 认证与用户

### 3.1 POST /auth/login

正文username/password为非空string。200 data为 `{token,expires_at,user,is_admin,is_read_only,account_type,submission_inspection_kind}`，同时设置会话Cookie。两个类型值相同，填报端固定使用 `submission_inspection_kind`，并在 `is_read_only=true` 时隐藏或禁用填报操作。

密码不trim；错误凭据、停用或锁定均401，message不泄露账户是否存在。默认5次失败锁10分钟，会话12h绝对/2h空闲。密码强度作为账户创建/改密校验，技术默认8–128字符，已有哈希验证不能因新建策略改变而拒绝旧密码登录。不设置发布或首次改密业务关卡。

### 3.2 GET /auth/me、POST /auth/logout、POST /auth/change-password

me无参数，200 data为 `{user,is_admin,is_read_only,account_type,submission_inspection_kind}`。logout无正文，200 `{logged_out:true}`，撤销当前会话并清Cookie。

change-password正文 `{old_password,new_password}`，均非空；旧密码错401，新密码不符合长度422。成功200 `{changed:true}`，撤销本人全部会话并清Cookie，重新登录。该接口不能修改管理员标记或账户类型。

### 3.3 用户管理

仅管理员；非管理员403。用户管理无用户物理删除入口。

| 方法/路径         | 请求                                                                                                                   | 成功data |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------- | -------- |
| GET /users        | page,page_size,keyword；keyword匹配登录名/显示名/工号                                                                  | 分页User |
| POST /users       | username,password必填；display_name默认空串，employee_no/department默认null，is_admin和is_read_only默认false，account_type默认NORMAL，operation_ids默认空列表 | 201 User |
| PATCH /users/{id} | display_name,employee_no,department,operation_ids,is_admin,is_read_only,account_type,status,password；至少一项           | 200 User |

POST 和 PATCH 接受 `operation_ids`。列表中的每个值必须是已启用的 `inspection_operation` 字典项 ID，非法值返回 422（`details.reason=invalid_operation`）。创建省略时默认为空列表；PATCH 省略时保留，传 null 或空列表整体清空。提交工序列表更新会撤销目标账户的会话并清除其填报幂等缓存。旧 `operation_id` 仍接受并映射为单元素列表。

username非空trim后唯一，不能PATCH改名；employee_no非空值唯一，空白归null。department为组织文字。PATCH不传保持；employee_no/department可null清空；display_name可空串但不接受null；is_admin/account_type/status/password不接受null；password是重置操作，不返回。status仅active/disabled；非法枚举422。

`is_read_only` 接受 JSON 布尔值。传 `null` 返回 400，PATCH 省略时保留原值。只读标记实际变化时，同一事务内撤销目标账户的会话并清除其填报幂等缓存。只读管理员仍有账户管理权限，包括更新只读标记。

重复登录名/工号409 user_exists；无效密码422；不存在404。不能停用自己或取消自己的管理员标记，409 self_admin_change_forbidden；不能让系统失去最后一个启用管理员。账户类型变化允许但当前会话将失效，不隐式修改旧单据类型。

停用、重置密码、账户类型变化同事务撤销会话；类型变化另清该用户领域幂等结果。is_admin更新由当前账户状态立即生效。任何操作不修改已存单据的纸面人名、计量单位或历史操作者姓名快照。

## 4. 字典、参考资料与辅助解析

### 4.1 目录模型与接口

DictItem为 `{id,category,code,label,sort_no,active,meta,created_at,updated_at}`。meta为object/null。类别只采用[参考资料](reference-data.md#1-基础维度)列出的inspection_operation与样品维度，不另保留同义工序类别。代码是稳定标识，标签是显示文字。

| 方法/路径              | 请求                                                                         | 响应data                                          |
| ---------------------- | ---------------------------------------------------------------------------- | ------------------------------------------------- |
| GET /dict/categories   | 无                                                                           | categories：类别字符串数组                        |
| GET /dict/items        | category可选，include_inactive默认false                                      | items,total；按category/sort_no/code排序          |
| POST /dict/items       | category,code必填；label默认code，sort_no默认0，active默认true，meta默认null | 200 DictItem，按category+code存在则维护，否则新增 |
| PATCH /dict/items/{id} | label,sort_no,active,meta；至少一项                                          | 200 DictItem                                      |
| GET /units             | 无                                                                           | items,total；固定PIECE/片目录项含id/code/name     |

以上所有登录用户可用，与填报类型无关。PATCH省略保持，meta:null清除，其他字段不接受null；空label回落code。category/code不能PATCH更名。停用后历史保留，新建组不得引用停用工序；字典标签变化不覆盖历史快照。单位目录只读，新增其他单位路径不提供。

### 4.2 参考部件号

Drawing为 `{id,seq_no,drawing_no,project_code,model_code,spec_code,size_code,side_code,class_code,is_rx,active,note,created_at,updated_at}`，除id/drawing_no/active/系统时间外均可null，is_rx可未知。部件号和序号的初始完整列表见[参考资料](reference-data.md#2-参考部件号)。

`GET /dict/drawings`：分页；可筛project/model/spec/size/side（精确）、keyword（图号包含）、include_inactive=false。返回分页Drawing，按seq_no、drawing_no、id升序；不能静默只返回前500项。

`POST /dict/drawings/import`：正文 `{items:[DrawingInput,...]}`，1–1000项，完整事务。DrawingInput不含id/系统时间；drawing_no非空必填，active默认true，其他字段默认null。按drawing_no精确命中更新；同请求重复图号或序号冲突422并给零起始index，全部回滚。成功200 `{inserted,updated,total}`。不接受自动猜分隔符的rows文本，不静默跳过坏行。停用可通过同图号维护active=false。这是参考目录维护，不是历史检验台账导入。

`GET /dict/sample-types` 返回 `{items,total}`，无需查询参数。每项含 `sample_type_id`、`seq_no`、`drawing_no` 和可空的 `sample_model`、`sample_spec`、`sample_size`、`sample_side`，按 `seq_no` 排序。正式登记和目标配置使用这里的 ID。数据来自 [完整图纸清单](reference-data.md#2-参考部件号)，通用图纸导入只更新辅助解析用的目录。

### 4.3 样品解析与确认

`POST /sample/parse` 正文 `{sample_raw}`，可省略/null/空串；原文原样返回。200 data：

```json
{
  "parsed":{"raw":"M2 S2 ND2 SMR","project":"M2","model":null,"spec":"S2","size":null,"side":null,"class":null,"is_rx":null,"tokens":["M2","S2","ND2","SMR"],"unknown_tokens":["ND2","SMR"],"confidence":0.4},
  "candidates":[],"drawing":null,"matched":false,"from_cache":false,
  "verified":false,"verified_by":null,"verified_at":null,"unmatched_reason":"partial","note":"部分字段未识别，请按原文核对"
}
```

示例假设无ND2别名及SMR组合规则；confidence数值只示意，不作为固定算法承诺。核心五项齐全但无参考项为no_drawing，无核心项为raw_only；缺五项为partial，即使命中参考图号也不补造项目。唯一可靠图号命中才matched=true并返回drawing，多候选放candidates不强选。失败匹配仍200。

`POST /sample/confirm` 正文sample_raw非空必填，project/model/spec/size/side/class/is_rx可空；这是完整确认映射，省略项按null，不与旧映射局部合并。class/is_rx含义仅辅助，不用来阻断检验保存。200返回同parse结构并标verified=true、verified_by/at。确认只更新缓存，不改任何业务记录。

`GET /sample/cache?sample_raw=...` 参数必填（可以空串），200返回 `{normalized_key,from_cache,parsed,verified,verified_by,verified_at}`。无缓存为from_cache=false，其余对象/确认值null，不临时创建业务记录。parse可以更新辅助缓存，GET只读。归一化只用于缓存键，不能覆盖原文或生产批身份。

### 4.4 人员候选

`GET /inspection-operations/{operation_id}/person-candidates` 按稳定工序 ID 和检验类型查询。`inspection_kind` 可为 `NORMAL` 或 `SAMPLING`，省略时取当前账户类型。普通账户仅查询本类型的可用项，跨类型返回 403 `inspection_kind_forbidden`。管理员可指定任一类型，并收到该名单中的冻结项及每项的 `frozen` 布尔值。

200 的 `data` 固定含 `paper_submitter`、`paper_inspector`、`paper_machine_operator`、`paper_handover_by` 四个数组，空项为 `[]`。每项返回 `{id,operation_id,inspection_kind,field,text}`。

启用且非只读的管理员可 POST 到同一路径，正文为 `{field,text}`，201 返回候选。同一工序、检验类型和字段下的相同组合返回原候选及原状态。PATCH 到该路径下的 `/{candidate_id}`，正文为 `{frozen:true}` 或 `{frozen:false}`，200 返回更新后的候选。维护接口均支持上述 `inspection_kind` 查询参数，并要求幂等键。维护记录操作者、时间和前后值，可按 `entity=person_candidate` 查审计。

同样权限的管理员可向 `/{candidate_id}` 发送 DELETE。请求携带 `X-Idempotency-Key`，正文留空。支持删除启用或冻结的候选，成功返回 200 和删除前的候选。PATCH 和 DELETE 按工序及检验类型定位候选，查无匹配时返回 404。删除保留已保存的单据文本，并记录 `delete` 审计。以后再次手填并收录同一组合时，会生成新的候选 ID。

候选允许多人。前端可以多选，并用半角空格拼接所选项的 `text`，按原有字符串字段提交。例如同时选中 `A`、`B` 和 `A B` 时，提交 `A B A B`，候选按 `A B` 收录或匹配。姓名间使用一个或多个半角空格，候选匹配忽略首尾空格、姓名顺序及重复姓名。首次收录时按各姓名首次出现的顺序显示，使用一个半角空格分隔。单据版本保存实际提交的文本。省略、null 或仅含半角空格表示未填。制表符、换行和全角空格等其他空白返回 422 `invalid_person_format`，`details.path` 指向 `text`、`content.<字段>` 或 `patch.<字段>`。格式校验适用于新单和实际变更的人员字段。手填组合随单据保存自动收录到对应工序和检验类型的名单。冻结的组合仍可手填并保持冻结。

## 5. 字段目录与模板

`GET /form-fields` 默认返回字段结构 `5`。传 `schema_version=2`、`3` 或 `4` 查询相应历史字段。200 data 为 `{schema_version,fields,surfaces,defect_categories}`，fields 每项为 `{path,label,type,nullable,read_only,order}`。结构 `4` 和 `5` 将 `batch_no` 和 `batch_no_source` 标记为只读。结构 `2` 和 `3` 保留 `scope` 定义。

`surfaces` 为 `{code,label}` 数组，固定按 `concave`、`convex`、`both` 排列。结构 `5` 用 `lines[].defects.*.concave` 等路径声明动态缺陷键，`defect_categories` 返回空数组。结构 `2` 的固定目录为 35 项，结构 `3` 和 `4` 为 37 项。 [历史字段目录](fields.md#5-缺陷编码与顺序)

`GET /form-templates` 返回 `{items,total}`，每项为 `{operation_id,operation_code,operation_label,template_version,schema_version,layout}`，列出启用工序。`GET /form-templates/{operation_id}` 返回单项，工序不存在返回 404。默认模板为 `general-4`，旧版可通过 `template_version=general-1`、`general-2` 或 `general-3` 读取。正常检验与抽检共用布局，各修订按自身版本解释。

### 5.1 全局缺陷项与工序分配

两个 GET 接口允许所有登录账号查询。维护接口仅启用且非只读的管理员可调用，要求 `X-Idempotency-Key`。修改及删除使用 `expected_version`，版本冲突返回 409 `version_conflict`。写入可传 `reason`，审计实体为 `defect_item` 与 `operation_defects`。

| 接口 | 请求与响应 |
| --- | --- |
| `GET /defect-items` | 返回 `{items,total}`。条目为 `{code,label,sort_no,active,legacy,version}`。默认包含启用和停用的自定义项。加 `include_legacy=true` 同时返回历史项。 |
| `POST /defect-items` | 正文为 `{label,reason?}`。201 返回启用的新项及稳定编码。名称去掉首尾空白，在自定义项中唯一。 |
| `PATCH /defect-items/{code}` | 正文包含 `{expected_version,label?,active?,reason?}`。名称及启用状态至少指定一项。200 返回更新项。停用项目从有效工序配置中退出，已保存的分配保留。 |
| `DELETE /defect-items/{code}` | 正文为 `{expected_version,reason?}`。未被修订引用的自定义项可删除，相关分配在同一事务移除，受影响工序版本推进。200 返回删除前的项目。已引用的项目返回 409 `defect_item_in_use`，可改为停用。 |
| `GET /inspection-operations/{operation_id}/defect-items` | 返回 `{operation_id,version,defect_codes,items}`。`defect_codes` 为完整分配，`items` 为当前启用且已分配的项目。初始版本为 1 且分配为空。 |
| `PUT /inspection-operations/{operation_id}/defect-items` | 正文为 `{expected_version,defect_codes,reason?}`。完整替换工序分配，可用空数组清空。只有启用的自定义项可新加入，已分配的停用项可保留或移除。200 返回更新后的工序配置。 |

旧版缺陷项仅用于历史，维护请求返回 409 `legacy_defect_item`，尝试分配返回 422 `invalid_defect_assignment`。缺陷配置按工序生效，两种检验类型共用。

## 6. 表单、订单批次与工序组

### 6.1 公共表单号登记

`GET /form-registrations` 返回表单登记分页，支持 `page`、`page_size` 和按表单号包含匹配的 `shared_form_no`、`keyword`。`GET /form-registrations/{id}` 按表单登记 ID 返回详情。登记列表包含尚无订单的表单。

启用且非只读的管理员可通过 `POST /form-registrations` 新建表单，响应 201 FormRegistration。

```json
{"shared_form_no":"QS-001","sample_type_id":"sample-type-05","form_total_qty":1000,"sample_raw":"送检原文","sample_project":"M2"}
```

表单号、样品类型和总登记数量必填。表单号去首尾空白后全局唯一，保留大小写、内部空格和标点。数量使用范围 0 至 9007199254740991 的整数，单位为片。样品原文、项目和审计原因可空。目录提供图纸原文、型号、规格、大小和左右。

`PATCH /form-registrations/{id}` 更正表单，正文附带 `expected_version` 和非空 `reason`，省略的登记字段保持原值。总登记数量须覆盖已分配量。响应含服务器计算的 `allocated_qty`、`remaining_qty` 和 `allocation_status`。待分配量大于零时为 `OPEN`，归零时自动为 `CLOSED`，重新出现配额时恢复为 `OPEN`。表单版本随表单更正、批次新增或配额变化推进。

`POST /form-registrations/{id}/order-batches` 在表单下登记批次，正文为 `{order_batch_qty,reason?}`，201 返回 ProductLot。服务端在校验配额的事务中生成表单内唯一的 `order_batch_no`，为从 `"1"` 开始递增的十进制字符串。成功请求同键重试返回原 ID 和编号。

`PATCH /order-batches/{id}` 通过订单批次 ID 更正数量，正文为 `{order_batch_qty,expected_version,reason}`。`reason` 必填。新数量须符合表单配额，且覆盖本批次正常检验各校验范围的有效表头累计量。更正后的工序状态和配额在同一事务提交。管理员可在表单闭合或批次已填报后更正。正常累计超限时可先合法作废相关检验单，再调整登记量。

`GET /order-batches` 是两类检验账号共用的填报候选。可按 `form_registration_id` 精确筛选、按 `shared_form_no` 包含匹配或按 `sample_identity` 精确匹配，`keyword` 搜索表单号、图纸及样品原文。使用 `page` 和 `page_size` 分页。每项分别提供 `shared_form_no`、`order_batch_no`、`order_batch_id`、批次数量及样品资料。候选的 `order_batch_no` 为至少两位的文本，如 `"01"`、`"09"`、`"10"`、`"100"`。前端用两个号码显示候选，用稳定订单 ID 建组。`GET /product-lots` 是同一候选列表。`GET /order-batches/{id}` 和 `GET /product-lots/{id}` 按 ID 读取批次详情，详情的批次号使用登记编号。

订单批次列表按 `created_at` 降序。同秒创建的记录按 `order_batch_no` 的数值降序，再按 `order_batch_id` 降序。

工序组、提交正文或补丁可回传表单号、完整样品类型和样品字段供核对，显式 null 同样参与校验。提交的字段须与订单所属表单的当前资料一致。表单登记写入时，型号、规格、大小、左右和图纸原文只能回传对应目录值。

#### 表单与订单批次归档

启用且非只读的管理员可调用 `POST /form-registrations/{id}/archive` 或 `POST /order-batches/{id}/archive`。正文为 `{expected_version,reason}`，原因须非空，并使用 `X-Idempotency-Key`。成功返回 200 及相应登记，版本加一，`archived_at` 为归档时点。归档表单同时归档其未归档的订单批次，每项版本分别推进，并在同一事务中记录 `archive` 审计。

登记的 `inspection_status.normal_state=CLOSED` 或下属没有有效单据时允许归档。没有有效单据包括完全没有填报和全部作废，检查覆盖正常检验与抽检。表单的完成判定包含配额闭合及全部批次正常检验结束。条件不满足时返回 409 `registration_not_archivable`，附登记 ID 和 `active_submission_count`。版本冲突返回 409 `version_conflict`。归档后，登记及下属填报写操作返回 409 `form_registration_archived` 或 `order_batch_archived`。相同幂等键重试回放原响应。

登记列表和批次候选默认隐藏归档项，列表传 `include_archived=true` 可同时查阅。未归档记录的 `archived_at` 为 null。详情、单据、统计、导出及历史报告继续可查。归档保留配额占用和编号，已保存的有效单据仍按原状态参与统计。

启用且非只读的管理员可调用 `POST /form-registrations/{id}/unarchive` 或 `POST /order-batches/{id}/unarchive` 撤销归档。请求同样使用 `{expected_version,reason}` 和 `X-Idempotency-Key`。成功返回 200 及相应登记，`archived_at` 清为 null，版本加一，并记录 `unarchive` 审计。相同幂等键重试回放原响应。

撤销表单归档时，同一事务恢复当次随表单归档的批次，各恢复批次版本加一。此前单独归档的批次须另行恢复。所属表单仍归档时，单独恢复批次返回 409 `form_registration_archived`。未归档的目标返回 409 `form_registration_not_archived` 或 `order_batch_not_archived`。版本冲突返回 409 `version_conflict`。缺少表单原归档事务记录时返回 409 `form_registration_archive_history_missing`。

恢复后的登记重新进入默认候选，并按现有权限及检验规则接受写入。恢复保留已占用的配额、原编号、工序组状态及检验单据。

### 6.2 GET/POST /product-lots/{id}/operation-groups

`is_read_only=true` 时，表单、订单批次、工序组和检验单的写请求统一返回 403（`details.reason=read_only`）。该限制优先于工序分配和管理员填报权限，覆盖批量新建、归组、更正、取消及结束或重新开放填报。所有登录用户均可查询和导出。

具备填报权限的普通账户只能创建和管理所属工序的工序组，也只能在所属工序下新建（含批量）、绑定、更正或取消单据。未归组时，普通账户须已分配启用工序，且只能操作自己创建的记录。工序校验失败返回 403（`details.reason=operation_forbidden`）。具备填报权限的管理员可操作所有工序，仍须满足 `account_type` 对应的 NORMAL 或 SAMPLING 检验类型。

GET 可选 `inspection_kind=NORMAL/SAMPLING/ALL`，默认 ALL。返回 `items/total`，每项含 `group`、`progress` 及适用时的 `completion`。progress 为 `registered_count`、`active_count`、`cancelled_count`、`incomplete_count`。registered 含取消单，incomplete 仅计有效缺项单。

POST 正文为 `{operation_id,inspection_kind?}`，路径 ID 为已登记订单批次的 `order_batch_id`。`operation_id` 为启用工序 ID，省略类型取当前账户，null 或非法枚举返回 400，相反类型返回 403。201 返回 OperationGroup，通常从 OPEN 和版本 1 开始，零目标 OQC 可在建组事务中关闭。已存在时返回 409 `operation_group_exists` 和现有组 ID。正常检验须先建立该批路线指定的前序组。ARC 建组后两支路均可独立建组。抽检直接选启用工序。

### 6.3 GET /operation-groups/{id}、POST /operation-groups/{id}/close 或 /reopen

GET 无参数，200 `{group,progress,completion?}`。正常检验关闭时返回 `close_kind=AUTO` 或 `MANUAL`。关闭后的正常组接受已有有效单补填、更正和取消。抽检组保持开放。

有数量目标的正常组在 `completion` 返回下列字段。两支路的 `recorded_qty` 和 `pending_total_count` 取两路合计，各组的 `progress` 继续按本组计算。

| 字段 | 含义 |
| --- | --- |
| available_qty | 当前可用的累计上限，单位为片 |
| target_qty | 最终关闭阈值，前序结果待定时为 null。OQC 按合并工序最终合格产出分档，可能低于 `available_qty` |
| recorded_qty | 有效单据当前版已填检验总数之和 |
| pending_total_count | 表头检验总数待补的有效单数 |
| linked_operation_id / linked_operation_group_id | 另一支路工序 ID 及已建组 ID，适用时返回 |
| can_close / can_reopen | 当前状态满足手动少收关闭或开放的业务条件。批次归档后均为 false，写入时另校验权限和版本 |

`close` 和 `reopen` 正文为 `{expected_version,reason}`，原因非空。`close` 要求正常后序的最终目标已知，至少一张有效单据，检验总数齐全且累计低于目标。`reopen` 适用于手动关闭的正常组。任一支路发起时用该组版本校验，同步关闭或开放两组。成功返回 200 `{group,progress,completion?}`，联动动作按两组分别记录审计，并在同一事务内推进版本。共同数量进度变化也推进两侧已建组的版本。

### 6.4 当前检验进度

表单和订单批次的 GET 列表及详情支持 `include_status=true`，在各记录上附加 `inspection_status`。`/product-lots` 及其详情也支持此参数。省略或传 `false` 时省略该字段。分页、筛选、登记资料和进度来自同一读快照。列表返回当前页各记录的进度，表单级进度覆盖该表单下全部订单批次。指定 `form_registration_id` 查询订单批次列表，可分页展开某张表单的批次进度。

**表单进度**包含 `normal_state`、`order_batch_count`、`closed_order_batch_count` 和 `operations`。`operations` 按检验类型及工序汇总，每项含 `operation_id`、`operation_label`、`inspection_kind`、涉及该工序的 `order_batch_count`、已建组的 `started_order_batch_count`、已关闭的 `closed_order_batch_count` 及数量字段。正常工序按各批已绑定的路线计入，抽检工序按已建组计入。任一批次已开始正常检验，表单即进入 `IN_PROGRESS`。配额已分完、存在订单批次且全部批次正常检验关闭时为 `CLOSED`。

**订单批次进度**包含 `normal_state`、`route_operation_count`、`closed_operation_count` 和 `operations`。正常检验按绑定路线列出每道工序及 `previous_operation_id`，随后列出已建组的抽检工序。各项含 `operation_id`、`operation_label`、`inspection_kind`、`operation_group_id`、`reporting_state` 和数量字段。路线内待建组的工序状态为 `NOT_STARTED`，组 ID 为 `null`。批次的 `normal_state` 在正常组建立后为 `IN_PROGRESS`，路线工序全部关闭后为 `CLOSED`。抽检组的填报状态为 `OPEN`。

表单和批次的 `normal_state` 初始为 `NOT_STARTED`，工序数组为空时返回 `[]`。工序数量字段包括 `active_submission_count`、`recorded_qty` 和 `pending_total_count`，分别表示有效单数、有效单当前版已知检验总片数以及缺少该数量的有效单数。ARC 后的两支路各自展示本工序实填量，合用的数量目标见工序组 `completion`。历史时点和逐单版本见第 9 节。

## 7. 检验单新建、保存与取消

### 7.1 POST /submissions

`content.shift` 为班次，可传任意字符串、空字符串或 null。PATCH 使用 `patch.shift` 更新，省略则保留。查询及历史响应在各版本的 `content` 中返回 `shift`，未填写的旧版本返回 null。查询参数不支持 `shift`。

正文为 `{operation_group_id,inspection_kind?,content}`。`operation_group_id` 必须指向已登记订单批次下的工序组。`content` 对象必填，可为 `{}`。类型省略时取账户类型，显式相反类型返回 403。表单号和样品资料由后端继承，提交的相关字段按 6.1 校验。

服务端按订单批次、工序和检验类型组成的组递增分配 `batch_no`，从字符串 `"1"` 开始，编号采用任意精度。唯一性覆盖同组自动号及其取消单。同键重试返回原单据 ID 和编号。单笔、批量任一项和更正只要携带 `batch_no` 就返回 400 `batch_no_read_only`，包括 null 和空字符串。

```json
{
  "operation_group_id":"group-a",
  "content":{
    "machine_no":"M01",
    "paper_unit_text":"片","paper_submitter":"王五","paper_submitted_date":"2026-11-04",
    "paper_inspector":"张三","paper_inspected_date":"2026-11-05",
    "paper_machine_operator":"李四","paper_handover_by":"钱七",
    "counts":{"total_qty":100,"qualified_qty":96,"defect_qty":4},
    "lines":[{"seq":1,"total_qty":100,"qualified_qty":96,"defect_qty":4,"defects":{"prick":{"concave":4,"convex":0,"both":null}},"remark":null}],
    "quantity_changes":[{"kind":"LOSS","direction":"DECREASE","quantity":null,"reason":"搬运破损，数量待核对","occurred_date":null,"occurred_at":null}],
    "remark":null
  }
}
```

此例为 NORMAL。SAMPLING 提交同样的 LOSS 条目会收到 422 `sampling_loss_forbidden`。保存成功返回 201 Detail，`state=ACTIVE`、`version=1`、`revision_no=1`，立即参与统计。既有未归组单使用 `unassigned=true` 查询，完整度缺 `operation_id`。

### 7.2 写入准入

停用工序的既有组接受历史查询。向关闭的正常检验组新增或归组返回 409 `operation_group_closed`。独立新建请求分别使用幂等键。

### 7.2.1 工序累计数量校验

正常检验在订单批次首次建正常组时绑定路线。累计取该批次有效单据当前版本的已知 `counts.total_qty`。首道目标及各道绝对上限为 `order_batch_qty`，超出返回 422 `total_qty_exceeds_order_batch_qty`。订单改量使用相同数量校验并重算该批正常组。

普通后序在路线前序有有效单据后，可在已提交合格量内先填。未知合格数或超过本单已填总数的合格数暂不计入。超出前序可用合格量返回 422 `total_qty_exceeds_previous_operation_qualified_qty`，附带组 ID、前序组 ID 和名称，以及本次校验使用的 `total_qty` 和 `previous_operation_qualified_qty`。

当前路线在 ARC 镀膜后并行设置 DMC+CNC+LOGO 和量测，两路共用该订单内 ARC 的可用合格量及订单数量上限。ARC 最终产出已确定、两路有效单表头总数齐全且合计到达目标时，两组同事务关闭，必要时补建零量空组。

OQC 以 DMC+CNC+LOGO 已知合格量为可用上限。两支路关闭且合并工序合格数齐全后，按其最终合格产出确定分档阈值。OQC 的有效单据表头总数齐全，且累计达到或超过阈值时自动关闭。累计仍受可用量及订单批次数量限制。全部走量测时目标为零，OQC 可跳过建组，已建空组可自动关闭。 [OQC 阈值表](requirements.md#31-分次填报与提前流转)

数量更正、取消和组状态操作会重算受影响的工序。后序超限时整次操作回滚。原自动关闭条件失效时重新开放相关组。抽检按工序标签独立保存和统计，适用独立发号和人员候选规则。

### 7.2.2 单据缺陷数量校验

除量测工序外，正常检验和抽检的新建、批量新建，以及更改检验总数、合格品数或提交明细数组的保存，均以合并后的整张单据校验。若 `counts.total_qty - counts.qualified_qty` 为正，所有明细行的凹面、凸面和双面缺陷格中已录入的正数之和须不小于该差值。允许同一片计入多个缺陷，`counts.defect_qty` 不参与本次比较。总数或合格数未知时暂缓比较。量测工序跳过此项比较。

不足时返回 422 `validation_failed`，`details.reason=insufficient_defect_qty`，`path` 为 `content.lines` 或 `patch.lines`，`required_defect_qty` 和 `recorded_defect_qty` 分别为所需及已录入的数量。批量另返回从 0 开始的失败项 `index`，整批回滚。历史原值及未改动这些字段的旧单更正沿用现有规则。

### 7.3 PATCH /submissions/{id}

正文为 `{expected_version,patch,reason?,operation_group_id?}`。`patch` 是内容补丁，仅归组时可省略。`reason` 可空，记录本次更正说明。

```json
{"expected_version":1,"patch":{"counts":{"qualified_qty":380,"defect_qty":20},"lines":[{"seq":1,"defects":{"prick":{"concave":20}}}],"remark":"核对纸单后更正"},"reason":"纠正计数"}
```

200返回Detail，单据version+1、新内容revision_no+1/current_revision_id更新，保存立即生效。未提字段保持，旧内容可查；不存在修订草稿和publish动作。

既有未归组单经核对后可传非空 `operation_group_id` 绑定。后端检查目标登记、归组权限及工序状态，并对正常检验执行数量校验。成功绑定与补填产生同一个内容版本并开始统计，原批号及其来源随单据保留。

已归组单据固定归属、检验类型和批次号。已归组时传顶层 `operation_group_id` 返回 400 `immutable_identity`。关闭的正常组仍可更正已有有效单，取消单返回 409 `submission_cancelled`。

### 7.4 POST /submissions/{id}/cancel

正文 `{expected_version,reason}`，reason非空白。200返回取消后的Detail；单据version+1，content/revision_no不变，state=CANCELLED，设置取消证据并退出当前统计。正常检验按新累计重新校验受影响的工序。

取消后的编号作废，计数继续递增。正常工序按数量规则重算。原键重试回放，新键重复取消返回 409 `submission_cancelled`。

### 7.5 POST /submissions/batch

正文为 `{items:[<7.1请求>,...]}`，接受 1–100 项新建。201 返回 `{items:[Detail,...]}`，编号与结果按输入顺序。同一项的协议或业务校验失败时返回该 HTTP 状态与错误码，`details.index` 为零起始位置。单据、编号计数、候选、工序状态、审计和成功缓存全部回滚。

### 7.6 GET /submissions、GET /submissions/{id}

GET 列表分页，每单返回一个 Detail，取消单保留最后版。已归组的列表和详情同时返回 `product_lot`（表单号、订单批次、样品资料）和 `operation_group`（`id`、`operation_id`、`operation_code`、`operation_label`、`inspection_kind`、`reporting_state` 及适用时的 `close_kind`）。未归组单据省略两个对象。以下筛选参数使用当前版和当前归属。

| 参数                                                                                | 语义                                                       |
| ----------------------------------------------------------------------------------- | ---------------------------------------------------------- |
| form_registration_id,order_batch_id,order_batch_no                                  | 精确筛选。批次号在表单内唯一，通常与表单号或表单登记 ID 组合，接受 `01` 和 `1` 两种写法 |
| product_lot_id,operation_group_id,operation_id                                      | 精确归属，`product_lot_id` 为订单批次 ID 的别名 |
| shared_form_no,sample_type_id,sample_identity                                        | 当前登记的表单号、类型 ID、图纸原文精确匹配                |
| inspection_kind                                                                     | NORMAL/SAMPLING/ALL，默认ALL                               |
| state                                                                               | ACTIVE/CANCELLED，默认两者均列                             |
| batch_no                                                                            | 精确批次号字符串，支持旧标签 |
| batch_no_source                                                                     | AUTO / LEGACY，区分同名旧标签和自动号 |
| machine_no,paper_inspector,paper_submitter,paper_machine_operator,paper_handover_by | 文字精确                                                   |
| paper_unit_text                                                                     | 仅片；其他值422                                            |
| sample_raw,sample_project,sample_model,sample_spec,sample_size,sample_side           | 当前样品原文和结构化值精确匹配                             |
| keyword                                                                             | 当前sample_raw、共享号或完整型号包含匹配                   |
| created_by,last_saved_by                                                            | 系统用户ID                                                 |
| unassigned                                                                          | true只未归组，false只已归组，省略两者                      |
| incomplete                                                                          | true只缺项，false只完整，省略两者                          |
| sample_project_missing                                                              | true项目未知/空白，false项目非空，省略两者；用于待拆解清单 |
| date_basis                                                                          | inspection_day默认；或created_at                           |
| from,to                                                                             | 可仅一端，按1.4；未知业务日不落入区间                      |

data除分页字段外含unknown_day_count，指满足其他非时间条件但业务日未知的单数，忽略日期区间；不将这些单算进items/total的已知日期区间。未给from/to则未知日单正常列入列表。GET详情无查询参数，200 Detail，不受默认类型筛选限制。

### 7.7 GET /submissions/export

筛选、排序及分页参数同 `GET /submissions`。省略 `all` 或传 `all=false` 时导出指定页。传 `all=true` 时保留筛选和排序，忽略 `page` 和 `page_size`，导出全部匹配单据。`-all` 是同义参数，不能与 `all` 同时传入。只传参数名（如 `?-all`）等同于 `true`。200 直接返回 XLSX 附件 `submissions.xlsx`。

每个工序一个以工序名称命名的工作表，正常检验和抽检共用该工序工作表。表内按表单号分区，表单区之间空一行。每区先写一行表单表头及一行表单汇总，紧接着逐个写入该表单的订单批次。每个订单批次先写一行批次表头及一行批次汇总，下一行是该批次共用的填报表头，此后每条填报单据占一行。表单区和批次区按匹配单据中首次出现的顺序排列，批次内明细沿用列表顺序。未归组记录单独放在“未归组”工作表，汇总后直接写填报表头和明细。无匹配数据时返回“无匹配数据”工作表。

三级表头仅首列不同，依次为“表单号”“订单批次号”“填报批次”，编号按文本写入。其余列依次为样品型号、检验时间、检验总数、合格品、不合格品、各不良项目、检验类型、批次号来源和备注。填报明细中检验类型为“正常检验”或“抽检”，批次号来源为“自动”或“历史”，备注取当前版本的 `content.remark`。汇总行的这三列留空。表头和汇总行分别使用旧版绿色与浅绿色底色，填报明细行无底色，内容居中。

样品型号取表单登记的完整图纸原文，单据明细缺失时取单据的样品原文。检验时间按单据录入精度显示，日期为 `YYYY-MM-DD`，时点为 UTC 秒精度，未录入时留空，汇总行填 `-`。检验总数、合格品、不合格品取单据表头计数，缺失时留空。当前启用项和本次单据曾录入数量的停用项各占一列。每列合计凹面、凸面和双面已录入的数量，未录入留空，明确填入的零显示为 0。表单汇总、批次汇总和明细均使用本次导出的单据，当前页导出时只统计该页的数据。

### 7.8 历史与差异

| 方法/路径                                     | 参数                             | 响应data                                     |
| --------------------------------------------- | -------------------------------- | -------------------------------------------- |
| GET /submissions/{id}/revisions               | page,page_size                   | 分页Revision，完整content；按revision_no倒序 |
| GET /submissions/{id}/revisions/{revision_id} | 无                               | {revision,derived,issues}                    |
| GET /submissions/{id}/diff                    | from,to，两个明确Revision ID必填 | from_revision_id,to_revision_id,changes      |

changes为 `{path,old,new}` 数组，路径对应content字段；lines按seq比较，变化条目整数组比较，新增/删除以null表达。历史版本必须属于指定单；跨单或不存在404。from/to相同允许changes=[]。不提供current等会漂移的别名。历史中派生提示使用该版schema和模板，不让新模板改变旧版解释。

## 8. 统计

### 8.1 筛选与统计资格

所有统计只纳入ACTIVE且已归组单据当前版本；未归组、取消及历史版不计。筛选可用7.6的归属、类型、批号、机台、纸面人员、样品字段、keyword、创建/保存人、日期范围，不能传state/unassigned/incomplete/sample_project_missing改变统计资格；若要完整度清单使用submissions列表。

inspection_kind默认NORMAL，可SAMPLING/ALL。选组与类型显式不一致422 inspection_kind_mismatch。没有类型筛选的读取全部可见，不等于统计默认ALL。

按检验单当前版本计算的统计响应包含 `as_of`、`through_event_id`、`included_revision_ids`、`unknown_day_count`、`notes`。`as_of` 和事件上界标识本次一致读快照。历史查询使用表单或订单批次报告。结果无数据时返回空集合、零计数和空良率。

### 8.2 数值结构及良率

AggregateNumber统一 `{value,known_sum,unknown_count,complete}`，unknown_count按缺该项的单数，complete=unknown_count==0，完整时value=known_sum否则null。空集合value/known_sum=0，unknown_count=0，complete=true。

```json
{"total_qty":{"value":null,"known_sum":100,"unknown_count":1,"complete":false},"qualified_qty":{"value":190,"known_sum":190,"unknown_count":0,"complete":true},"defect_qty":{"value":10,"known_sum":10,"unknown_count":0,"complete":true}}
```

`pass_rate` 用合并后的表头计数计算百分数，精确四舍五入到两位小数。可计算时 `pass_rate_reason` 为 null。无法计算时 `pass_rate` 为 null，原因按 `no_records`、`incomplete_denominator`、`incomplete_numerator`、`incomparable_counts`、`zero_denominator` 的顺序判定。任一单或合计分子超过分母时视为不可比。

### 8.3 GET /stats/dimensions、GET /stats/summary

维度目录无参数，返回 `{dimensions:[{code,label,source},...]}`。summary的group_by可省略（只总计），或逗号分隔维度，重复维度/非法维度400并附supported。可使用page/page_size对分组分页，total_groups为全部分组数；统计total不受分组分页影响。

支持 `form_registration_id`、`order_batch_id`、`order_batch_no`、`product_lot_id`、`shared_form_no`、`sample_type_id`、`sample_identity`、`operation_id`、`inspection_kind`、`batch_no`、`batch_no_source`、`machine_no`、`paper_unit_text`、`paper_inspector`、`paper_submitter`、`paper_machine_operator`、`paper_handover_by`、`sample_project`、`sample_model`、`sample_spec`、`sample_size`、`sample_side`、`sample_raw`、`created_by`、`last_saved_by`、`inspection_day`、`inspection_month`。表单号与样品信息按当前登记筛选和分组，计数与其他纸面内容取有效单据当前版。

分组单元为 `{key,submission_count,counts,pass_rate,pass_rate_reason}`。key为维度值对象，未知值null，不能用“(未填)”替代真实值或用竖线拼接键。NORMAL/SAMPLING单类型data：

```json
{"group_by":["operation_id"],"groups":[],"total_groups":0,"page":1,"page_size":20,"total":{"submission_count":0,"counts":{"total_qty":{"value":0,"known_sum":0,"unknown_count":0,"complete":true},"qualified_qty":{"value":0,"known_sum":0,"unknown_count":0,"complete":true},"defect_qty":{"value":0,"known_sum":0,"unknown_count":0,"complete":true}},"pass_rate":null,"pass_rate_reason":"no_records"},"as_of":"2026-11-05T01:00:00Z","through_event_id":0,"included_revision_ids":[],"unknown_day_count":0,"notes":[]}
```

ALL强制将inspection_kind加入group_by，total改为totals（分别含NORMAL、SAMPLING的分组总计），不提供混合total。跨工序total的notes明确“检验工作量，可能重复计入同件产品”，不称产品产量或全流程良率。

### 8.4 GET /stats/defects

使用 8.1 范围筛选，无分组和分页。返回 `{defects,as_of,through_event_id,included_revision_ids,unknown_day_count,notes}`。每项为 `{code,label,applicable_count,surfaces}`，按稳定编码汇总，`label` 使用当前目录名称。结果包含启用项及选中修订曾适用的停用项。`surfaces` 按 `concave`、`convex`、`both` 各返回 AggregateNumber。

先在每单选定版合并多行，再跨单。适用缺陷项的任一行格未知或无明细时，该单为该表面的 `unknown_count` 贡献 1。`known_sum` 保留已填部分。不适用的单据不计入 `applicable_count` 或未知数。`applicable_count=0` 时 `value=null`，`complete=false`。合计代表缺陷镜片计次。`ALL` 返回 `partitions` 数组，逐检验类型计算。

### 8.5 GET /stats/quantity-changes

使用8.1范围，无group_by/分页。单类型data为 `{groups,as_of,through_event_id,included_revision_ids,unknown_day_count,notes}`。每组 `{kind,direction,item_count,quantity}`，quantity使用AggregateNumber但unknown_count按未知数量条目数计，而不是单数。仅出现过的类型/方向有组；空集合groups=[]。UNKNOWN方向单列，不强行净额相减。

SAMPLING不可能通过本契约新建LOSS；历史异常资料若存在须明确报告data_quality_issues，不能静默视为合法或混入正常损耗。ALL按partitions类型分区。变化声明不自动扣改counts，也不代表准确库存流水。

### 8.6 GET /stats/workload

需要区分两类工作量：metric=inspection（默认）时按by=paper_inspector/created_by/last_saved_by（默认paper_inspector）汇总当前有效已归组单；使用8.1筛选和分组分页，返回 `{metric,by,groups,total_groups,page,page_size,...快照字段}`，groups为8.3分组单元。系统账号维度表示这些单的创建/最近保存归属，不称全部操作次数。ALL强制分类型。

metric=save_actions时by只能saved_by，from/to必须系统秒精度时点且两端必填，范围[saved_at from,to)。可按表单登记 ID、表单号、订单批次 ID 或批次号、`operation_id`、`inspection_kind`（默认 NORMAL）和 `saved_by` 筛选；不能传内容/业务日筛选。统计成功内容保存事件，含后来取消单与未归组单的保存，后续取消不会抹掉动作；归组条件取该次保存后的状态，未归组不满足生产批/工序筛选。返回分页 `{metric,by,items:[{saved_by,inspection_kind,save_count,distinct_submission_count}],total,page,page_size,as_of,through_event_id}`，不返回检验量。保存动作不因一个事务有多条审计事件而重复计数。

### 8.7 GET/POST /pass-rate-targets、PATCH /pass-rate-targets/{id}

`GET /pass-rate-targets?inspection_kind=NORMAL` 向所有登录用户返回该检验类型下全部工序及其目标。`inspection_kind` 必填，接受 `NORMAL` 或 `SAMPLING`。`ALL`、重复参数和额外参数均返回 400。

`data` 为 `{inspection_kind,items,total}`。每个工序项含 `operation_id`、`operation_code`、`operation_label`、`active` 和 `targets`。未配置目标的工序返回 `targets:[]`。目标项含 `id`、`inspection_kind`、`operation_id`、`sample_types`、`target_percent`、`version` 和 `actual`。每个成员提供 `sample_type_id`、`seq_no` 和图纸原文 `drawing_no`，以及目录中的型号、规格、大小和左右。

`actual` 按该工序、检验类型和样品类型范围内的所有有效归组单据当前版计算。它返回 `submission_count`、`total_qty`、`qualified_qty`、`pass_rate`、`pass_rate_reason`，数量结构和不可计算原因见 8.2。组合实际值以合并后的表头合格数之和除以检验总数之和，类型 05 的 9/10 和类型 06 的 80/100 合并后为 89/110，即 80.91%。若累计数超出安全整数范围，目标仍可查询，实际合格率为 null，原因是 `quantity_overflow`，两项数量汇总省略。

启用且非只读的管理员可为两类检验配置目标。POST 成功返回 201，PATCH 成功返回 200。写接口返回保存后的目标配置，实际合格率通过 GET 查询。

```json
{"inspection_kind":"NORMAL","operation_id":"op-a","sample_type_ids":["sample-type-05","sample-type-06"],"target_percent":95.25}
```

`sample_type_ids` 至少包含一个目录 ID，组合内的 ID 须各不相同。成员顺序不影响组合身份，同工序、同检验类型下相同集合冲突时返回 409。单项及包含它的组合可独立配置。`target_percent` 为 0 至 100 的 JSON 十进制数，最多两位小数。无效类型、工序、成员或目标值返回 422。

PATCH 使用 `expected_version`，可更新正文中的任一配置项，省略保持。POST、PATCH 均可附上 `reason`，配置改动记录到 `pass_rate_target` 审计事件。版本冲突返回 409。

## 9. 报告

### 9.1 表单和订单批次时点报告

`GET /reports/form-registrations/{id}` 和 `GET /reports/product-lots/{id}` 分别按表单登记 ID 和订单批次 ID 读取追溯报告。

`inspection_kind` 取 NORMAL（默认）、SAMPLING 或 ALL。省略 `as_of` 时使用当前系统快照，指定时须带时区和秒精度且不晚于现在。可在传入 `as_of` 时提供 `through_event_id`，值须为所选时点已提交事务的末事件。

| 响应字段 | 含义 |
| --- | --- |
| form_registration | 时点的表单登记及配额状态 |
| order_batches | 表单报告中的批次，按订单批次号顺序返回 `{product_lot,groups}`，包含当时尚无工序组的批次 |
| summary | 表单报告按同工序、同检验类型汇总订单有效结果 |
| product_lot,groups | 订单报告中的该批次及其在截止视图已存在的工序组 |
| as_of,through_event_id,history_started_at | 截止时点、完整事务上界和历史起点 |
| included_revision_ids,notes | 参与小计的版本 ID 和统计口径 |

每个 `groups` 元素为 `{group,submissions,progress,completion?,subtotal}`。单据详情包括当时已作废的单据，subtotal 只计当时有效的当前版本。正常组的 `completion` 使用当时的订单数量、绑定路线及有效表头数量计算。ALL 按检验类型展示各组及各工序小计。

在同一秒内可用 `as_of` 和 `through_event_id` 复验相同视图。截止时点早于历史起点时返回 422 `history_unavailable`，当时尚未登记的表单或订单批次返回 404。

### 9.2 GET /reports/operations/{id}

from/to两端必填；date_basis默认inspection_day，也可created_at；可按 `form_registration_id`、`shared_form_no`、`order_batch_id`（或 `product_lot_id`）、`order_batch_no`、检验类型及分页筛选，检验类型默认 NORMAL。操作工序ID存在但无记录200空结果，不存在404。格式/逆序422，缺端点400。

200 data为 `{operation,items,total,page,page_size,summary,active_count,cancelled_count,incomplete_count,unknown_day_count,date_basis,from,to,as_of,through_event_id}`。items为Detail，另附表单登记 ID、表单号、订单批次 ID 和批次号、图纸原文及列表版本 ID；每单当前版筛选。取消资料可列，incomplete_count仅有效缺项单。

summary为整个筛选范围的有效结果，不限当前页，含按表单登记 ID、订单批次 ID 及检验类型的 groups、单类型total或ALL的totals、included_revision_ids和notes；结构复用8.3。unknown_day_count为满足工序/生产批/类型等非时间条件但业务日未知的单数，按状态分别显示在notes或明细计数说明，不假装区间内记录。

报告取当前版本在业务/创建日期范围的查询，可因后来业务日期更正而改变。需要过去系统状态用9.1；翻页时若发生并发写入，应重新查询/保留快照标识核对，不承诺不同HTTP请求自动锁同一快照。

## 10. 审计与公开信息

`GET /audit-logs` 登录可读，支持分页及 `entity`、`entity_id`、`actor_id`、`from`、`to` 筛选，日期按系统时点 `[from,to)` 计算。可查询 `form_registration`、`order_batch`、`operation_group`、`submission`、`pass_rate_target`、`user`、`dict_item`、`sample_cache`、`auth`。响应含 `items`、`total`、`page`、`page_size`，每项为 `{event_id,transaction_id,actor_id,actor_name,action,entity,entity_id,before,after,reason,created_at}`，按 `event_id` 倒序。表单的 `create`、`update`、`allocation_changed` 以表单登记 ID 查询，订单批次的 `create`、`update` 以订单批次 ID 查询。登记和目标维护均独立于单据的 `content_saved`，业务历史的事件上界采用可回放事务的末事件。

管理员可按 `person_candidate` 查询收录、冻结、恢复和删除。两支路联动动作的两条工序组状态事件共享 `transaction_id`。旧事件的 `before` 和 `after` 保留当时的结构。

`GET /healthz` 无包装返回 `{status:"ok",time:<UTC时点>}`；依赖不可用时503返回status=unavailable。`GET /` 无包装返回name/version，版本信息不表示文档功能已全部通过验收。

## 11. 低优先级计划能力

检验单 XLSX 导出见[导出接口](#77-get-submissionsexport)。CSV 导出、纸单打印/PDF 和历史台账导入仍在计划中。打印包含全部纸面栏目；历史导入须有预览、逐行错误、明确身份映射与防重，不得自动覆盖已有单或伪造跨工序来源。

## 12. 调用流程

1. 登录，读取账户固定填报类型；需要时获取字段目录、工序、固定计量单位和模板。
2. 管理员从完整图纸目录选择类型，先登记表单号和总片数，再按生产进度登记订单批次。填报用户从公共候选读取表单号和订单批次号，以订单批次 ID 选建当前检验类型的工序组。
3. 按稳定工序 ID 一次读取四项人员候选，填报时可选择候选或手填。新建单据提交可写字段，保存后显示响应中的批次号。更正用单据 ID、`expected_version` 和写入幂等键。
4. 保存成功立即以当前版统计，按返回的缺项补填资料。
5. 使用组详情的 `completion` 展示可用量、最终目标与可选的关联支路。共同少收时对任一支路提交组版本和原因，并刷新两组及 OQC 的状态。
6. 查询统计时区分 null 和 0，按检验类型查询工序目标与组合实际值。复验历史报告时保留 `as_of` 和 `through_event_id`。
