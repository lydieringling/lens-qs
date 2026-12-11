# v2 字段目录

本文定义纸面栏目、样品信息和检验内容的字段含义。接口封装见 [API](api.md)，身份与版本关系见 [系统设计](design.md)。栏目数量不等于 JSON 字段数量；计算值、身份字段与可编辑内容分别列明。

## 1. 身份与填报标记

| 字段 | 中文 | 含义 |
|---|---|---|
| shared_form_no | 共享表单号 | 去首尾空白后全局唯一，跨工序与检验类型共享 |
| sample_type_id | 完整样品类型 ID | 登记、单据、筛选与目标使用的稳定目录引用 |
| sample_type_seq_no | 图纸序号 | 展示登记选中的完整图纸对应序号 |
| sample_identity | 完整图纸原文 | 按目录逐字显示所选的“对应图纸” |
| form_registration_id | 表单登记 ID | 父表单的稳定主键 |
| form_total_qty | 表单总登记数量 | 非负安全整数，单位为片 |
| allocated_qty / remaining_qty | 已分配量 / 待分配量 | 分别为该表单订单登记数量合计、总数减去合计 |
| allocation_status | 表单配额状态 | 待分配量大于零为 OPEN，等于零为 CLOSED，由服务端计算 |
| order_batch_id | 订单批次 ID | 系统稳定关联键，工序组的 product_lot_id 指向此 ID |
| order_batch_no | 订单批次号 | 只读。由系统在同一表单内从 1 递增的十进制字符串 |
| order_batch_qty | 订单批次数量 | 单位为片，正常检验首道目标及各道绝对上限 |
| operation_id | 工序 ID | 工序字典项稳定 ID；工序显示名称单独返回 |
| inspection_kind | 检验类型 | NORMAL 正常检验 / SAMPLING 抽检 |
| batch_no | 检验批次号 | 只读。自动号是从 1 开始的组内十进制字符串，历史标签原样返回，可空 |
| batch_no_source | 批次号来源 | 只读。AUTO 为自动号，LEGACY 为历史标签 |
| machine_no | 机台号 | 本检验批次使用的设备文字；同一设备可对应多张单据 |
| shift | 班次 | 可空自由文本，保留原文和空字符串。随内容版本保存与返回，旧版缺省为 null，不参与筛选 |

订单批次号用于选择生产批次。检验批次号用于定位该订单的工序组内拆分，明细行记录该检验单内部的计数。工序间以订单批次和累计量为追溯粒度。

## 2. 纸面栏目

| 纸面栏目 | 内容字段 | 类型 | 说明 |
|---|---|---|---|
| 单位 | paper_unit_id / paper_unit_text | string/null | 计量单位固定为“片”，可传固定目录 ID 或文字“片”；其他值后端拒绝，不得用用户部门代填 |
| 送检人 | paper_submitter | string/null | 纸面人名文字 |
| 送检时间 | paper_submitted_date / paper_submitted_at | date/instant/null | 同一事件两种精度，至多一项非空 |
| 检验人 | paper_inspector | string/null | 纸面实际检验人员，不是代录账号 |
| 检验时间 | paper_inspected_date / paper_inspected_at | date/instant/null | 与系统录入时间分开 |
| 操机员 | paper_machine_operator | string/null | 纸面人名文字 |
| 交接员 | paper_handover_by | string/null | 纸面人名文字；记录此人不代表存在收发交接流水 |

四项人员字段保存纸面原文，可空。一个或多个半角空格分隔多人，首尾空格和重复姓名在候选匹配时忽略。制表、换行和全角空格等其他空白在新建或实际修改人员字段时返回格式错误。候选按同工序、同检验类型和同字段去重，按首次收录时各姓名首次出现的顺序显示。系统操作者使用独立的账户字段。

计量单位可未知，缺项只提示。有值时须为“片”或对应的固定 ID。用户的部门资料与纸面计量单位分开。日期未知为 null，只知日期时按日期精度保存。时间传输与校验详见 API 的日期约定。

## 3. 样品信息

| 字段 | 含义 | 示例 |
|---|---|---|
| sample_raw | 登记的样品原文，逐字保存 | M2 S2 ND2 SMR |
| sample_project | 登记的项目，可空 | M1、M2 |
| sample_model | 完整图纸中的型号 | VID1、VID1 Rx、VID2 |
| sample_spec | 规格 | S1、S2 |
| sample_size | 大小 | MD、SM、LG |
| sample_side | 左右 | L、R |

管理员维护原文和项目，型号、规格、大小和左右随所选完整图纸提供，未确认的属性为空。样品字段可用于检索和分组。正式单据由后端继承登记字段，既有未归组单据保留各版本的原始资料，归组保存时采用所选登记。

结构类别 class、处方标记 is_rx、参考图号 drawing_no、参考序号 seq_no、unknown_tokens、confidence 是解析辅助结果。MONOC/BINOC/Rx 的现场含义未定，不作为必填或保存门槛；缺少明确标记时保持未知，不能从未出现 Rx 自动证明 is_rx=false。

## 4. 计数、明细及备注

| 字段 | 含义 | 约束 |
|---|---|---|
| counts.total_qty | 表头检验总数，正式统计来源 | 非负整数/null |
| counts.qualified_qty | 表头合格品数，正式统计来源 | 非负整数/null |
| counts.defect_qty | 表头不合格品数，正式统计来源 | 非负整数/null |
| pass_rate | 良率，百分数 | 服务端计算，只读；无有效分母时为 null |
| lines | 单据计数/缺陷明细 | 数组，可空数组；不代表设备或批次执行分段 |
| lines[].seq | 明细行序号 | 正整数，同一内容版本内唯一 |
| lines[].total_qty / qualified_qty / defect_qty | 行计数，仅合计核对表头 | 非负整数/null |
| lines[].defects | 类别与表面的计数对象 | 每格非负整数/null，详见下表 |
| lines[].remark / remark | 行备注 / 单据备注 | string/null |

空白与零不同：null 或未填表示不知道，0 表示明确没有。表头 counts 是三项正式数量及良率的唯一来源；明细计数不回填或覆盖表头，表头未知不会由明细补齐。不提供 declared_counts 或纸面数量声明的独立原始值字段。line_totals 和 count_differences 为只读核对值，结构见 API。

缺陷格每格记录“具有该类缺陷的镜片数量”，不是比例或缺陷点个数。同片可能跨类别重复计入，缺陷格子合计不能作为唯一不合格品数。表格下方额外手写率值（例如 A：100%）不建字段。

除量测工序外，检验总数减去合格品数为正时，新建或更改相关字段须录入足够的缺陷数量。校验累加各明细行的正数缺陷格。空值仍保留为未知，零值保留为明确的零。 [缺陷数量校验](api.md#722-单据缺陷数量校验)

## 5. 缺陷编码与顺序

每个类别固定三个表面，顺序为 `concave`（凹面）、`convex`（凸面）、`both`（双面）。字段结构 `5` 的缺陷键来自工序分配目录。修订保存适用编码与名称，适用项的未填格表示未知，明确填 `0` 表示零。 [缺陷项目录接口](api.md#51-全局缺陷项与工序分配)

下表记录字段结构 `2` 至 `4` 的历史编码。结构 `2` 使用前 35 项，其余旧结构使用全部 37 项。结构 `0019` 将这些编码保留为停用的历史项目。

| 顺序 | 编码 | 中文 |
|---|---|---|
| 1 | prick | 点伤 |
| 2 | scratch | 划伤 |
| 3 | flange_prick | 法兰边点伤 |
| 4 | flange_scratch | 法兰边划伤 |
| 5 | collapse_edge | 崩边 |
| 6 | coating_particle | 涂层瑕疵 |
| 7 | bright_spot | 亮点 |
| 8 | crack | 裂 |
| 9 | overflow_glue | 溢胶 |
| 10 | discolor_particle | 变色不良颗粒 |
| 11 | protective_particle | 保护不良颗粒 |
| 12 | spin_particle | 旋涂颗粒 |
| 13 | fiber | 纤维 |
| 14 | flange_particle | 法兰边颗粒 |
| 15 | hardening_bubble | 加硬气泡 |
| 16 | hairline_crack | 发丝裂 |
| 17 | dirt | 脏污 |
| 18 | spin_mark | 旋痕 |
| 19 | raised_point | 凸点 |
| 20 | recess | 凹坑 |
| 21 | bubble | 气泡 |
| 22 | shape | 面形 |
| 23 | watermark | 水印 |
| 24 | hard_spot | 加硬点 |
| 25 | flange_round_point | 法兰边圆点 |
| 26 | severe_flange_damage | 严重法兰边伤 |
| 27 | garbage | 垃圾 |
| 28 | flange_damage | 法兰边伤 |
| 29 | flange_imprint | 法兰边印痕 |
| 30 | press_imprint | 压痕/法兰边压痕 |
| 31 | flow_mark | 流痕 |
| 32 | inner_fold | 镜内褶皱 |
| 33 | flange_fold | 褶皱/法兰边褶皱 |
| 34 | inner_flow_glue | 内挂流/挂流 |
| 35 | flange_recess | 法兰边凹痕 |
| 36 | cnc_defect | CNC缺陷 |
| 37 | dmc | DMC |

旧单未填写的格继续按原统计口径计为未知。历史编码中的“加硬点”与“垃圾”保留为两个独立类别。双面和单面的已填数量各自累计。

## 6. 数量变化说明

| 字段 | 类型 | 含义 |
|---|---|---|
| kind | LOSS / ADJUSTMENT / OTHER | 损耗 / 数量调整 / 其他说明 |
| direction | DECREASE / INCREASE / UNKNOWN | 减少 / 增加 / 方向未知；LOSS 仅 DECREASE |
| quantity | 非负整数/null | 可只写原因，数量未知 |
| reason | 非空 string | 本条说明内容 |
| occurred_date / occurred_at | date/instant/null | 可未知；至多一个非空 |

条目从属于某一内容版本。修订时完整替换数组，历史条目保留。损耗不是不合格品的别名；保存损耗不自动扣 counts。SAMPLING 抽检禁止 LOSS，前后端都校验；封存、返还等不能一概当成 LOSS。方向未知的变化单列，不强行正负相抵；不同单据同一原因也不证明是互不重复的实物事件。

## 7. 系统留痕与派生字段

系统生成单据 ID、内容版本 ID/号、对象 version、创建人/时间、最近保存人/时间、取消人/时间/原因。每次修改有可信系统操作人及变更前后记录。调用方不得写入或伪造这些值。

`is_complete/missing_fields` 只描述资料缺项；`issues` 描述核对提示；`pass_rate` 描述可计算的检验结果。这三者不互相替代，不表达审批通过、实物流转完成或全流程质量结论。

表单登记和订单批次各有 `version`。表单资料和配额事件以 `form_registration` 查询，订单登记及改量以 `order_batch` 查询。

## 8. 工序合格率目标

| 字段 | 含义 |
|---|---|
| operation_id / inspection_kind | 目标适用的工序和检验类型 |
| sample_type_ids | 写入时指定的完整样品类型 ID 集合 |
| sample_types | 查询时返回的成员及完整图纸原文 |
| target_percent | 0 至 100 的目标百分数，精度为两位小数 |
| actual.pass_rate / actual.pass_rate_reason | 按目标范围合并当前表头计数后的实际合格率或未知原因 |
