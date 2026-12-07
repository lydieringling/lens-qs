# v2 样品参考资料

本文列出完整样品类型和辅助解析资料。表单号登记和合格率目标共用 [完整图纸清单](../backend/data/reference_drawings.csv)，使用 `GET /api/v2/dict/sample-types` 获取稳定类型 ID、序号和原文。表单登记保存样品类型和现场原文，各订单批次继承这份资料。字段定义见[字段目录](fields.md)。

## 1. 基础维度

| 类别 | 初始候选值 | 用途 |
|---|---|---|
| inspection_operation | 一次加硬、PhCh旋涂变色、二次加硬、ARC镀膜、DMC+CNC+LOGO、量测、OQC+包装 | 正常检验按订单批次绑定的路线填报，抽检使用启用工序作为标签 |
| sample_project | M1、M2 | 项目，独立录入，不能从下面的图号清单反推 |
| sample_model | VID1、VID1 Rx、VID2、SINGLET | 型号片段 |
| sample_spec | S1、S2 | 规格 |
| sample_size | MD、SM、LG | 大小 |
| sample_side | L、R | 左右 |
| sample_class | MONOC、BINOC、MONOC_AND_BINOC | 可选参考属性，最后一项显示为 MONOC & BINOC |

字典别名用于辅助匹配。登记的完整类型从图纸目录选择，每项 ID 引用整条图纸，型号、规格、大小和左右随该项提供。项目由管理员维护，未给出时保持未知。

后端启动时按工序清单同步启用状态和展示顺序。正常路线的前序关系按稳定工序编码确定，ARC 镀膜后分为 DMC+CNC+LOGO 和量测，OQC+包装承接 DMC+CNC+LOGO。旧库保留 `GENERAL` 供历史数据引用。 [工序清单](../backend/data/inspection_operations.csv) · [维护规则](../backend/README.md#工序映射表与启动同步) · [路线设计](design.md#32-订单批次路线)

## 2. 参考部件号

| 序号 | 部件号原文 | 型号 | 规格 | 大小 | 左右 | 结构类别标记 |
|---|---|---|---|---|---|---|
| 05 | S1 - MD - R - VID2 - MONOC & BINOC | VID2 | S1 | MD | R | MONOC & BINOC |
| 06 | S1 - MD - L - VID2 - MONOC & BINOC | VID2 | S1 | MD | L | MONOC & BINOC |
| 07 | S1 - LG - R - VID2 - MONOC & BINOC | VID2 | S1 | LG | R | MONOC & BINOC |
| 08 | S1 - LG - L - VID2 - MONOC & BINOC | VID2 | S1 | LG | L | MONOC & BINOC |
| 09 | S2 - SM - R - VID2 - MONOC | VID2 | S2 | SM | R | MONOC |
| 10 | S2 - SM - L - VID2 | VID2 | S2 | SM | L | 未标注 |
| 11 | S2 - MD - R - VID2 - MONOC | VID2 | S2 | MD | R | MONOC |
| 12 | S2 - MD - L - VID2 - MONOC | VID2 | S2 | MD | L | MONOC |
| 13 | S1 - MD - L - VID1 Rx | VID1 Rx | S1 | MD | L | 未标注 |
| 14 | S2 - SM - L - VID1 RX | VID1 RX | S2 | SM | L | 未标注 |
| 15 | S1 - MD - R - VID1 Rx MONOC & BINOC | VID1 Rx | S1 | MD | R | MONOC & BINOC |
| 16 | S1 - MD - L - VID1 Rx MONOC | VID1 Rx | S1 | MD | L | MONOC |
| 17 | S1 - LG - R - VID1 Rx MONOC & BINOC | VID1 Rx | S1 | LG | R | MONOC & BINOC |
| 18 | S1 - LG - L - VID1 Rx BINOC | VID1 Rx | S1 | LG | L | BINOC |
| 19 | S1 - LG - L - VID1 Rx MONOC | VID1 Rx | S1 | LG | L | MONOC |
| 20 | S2 - SM - R - VID1 RX | VID1 RX | S2 | SM | R | 未标注 |
| 21 | S2 - MD - R - VID1 RX | VID1 RX | S2 | MD | R | 未标注 |
| 22 | S2 - MD - L - VID1 RX | VID1 RX | S2 | MD | L | 未标注 |
| 23 | S2 - MD - L-SINGLET NON-RX | SINGLET | S2 | MD | L | 未标注 |
| 24 | S1 - MD - L - SINGLET NON-RX-MONOC | SINGLET | S1 | MD | L | MONOC |
| 25 | S2 - SM - L - SINGLET NON-RX | SINGLET | S2 | SM | L | 未标注 |
| 26 | S1 - LG - L - SINGLET NON-RX-MONOC | SINGLET | S1 | LG | L | MONOC |
| 27 | S1 - MD - R - VID2 | VID2 | S1 | MD | R | 未标注 |
| 28 | S1 - MD - L - VID2 | VID2 | S1 | MD | L | 未标注 |
| 29 | S1 - LG - R - VID2 | VID2 | S1 | LG | R | 未标注 |
| 30 | S1 - LG - L - VID2 | VID2 | S1 | LG | L | 未标注 |
| 31 | S2 - SM - R - VID2 | VID2 | S2 | SM | R | 未标注 |
| 32 | S2 - MD - L - VID2 | VID2 | S2 | MD | L | 未标注 |
| 33 | S2 - MD - R - VID2 | VID2 | S2 | MD | R | 未标注 |

每条完整图纸有独立的 ID，例如序号 05 对应 `sample-type-05`。序号 27 至 33 的 VID2 图纸与带结构类别标记的图纸分别登记。清单中的 `S2 - SM - L - VID2` 沿用序号 10。图纸原文保留包括 Rx/RX 在内的大小写，缺失的属性保持未知。`NON-RX` 是非处方标记。结构迁移装载完整类型，通用 `/dict/drawings/import` 维护辅助参考资料，导入的数据仅用于一般参考和解析。

## 3. 解析约束与示例

1. 原文单独保留。全半角、大小写、空白和分隔符归一化仅用于匹配及缓存键。
2. 按 token 集合匹配维度，不按字符串位置取字段。组合标记保留组合语义。
3. 对 `M2 S2 ND2 SMR`，可识别 M2/S2；ND2 没有别名时进入 unknown_tokens。SMR 只有在明确的组合拆解规则命中时才拆成 SM/R，不能把任意字符串按末尾字母拆开。
4. 对 `S1 - MD - R - VID2 - MONOC & BINOC`，可匹配参考项 05，但项目仍为未知；不能因匹配到图号补出 M1 或 M2。
5. 同一维度出现互相冲突的候选值时返回候选和提示，等待人工选定，不按任意遍历顺序选一个。
6. 人工确认映射记录确认人和时间，不自动创建生产批或修改检验单。缓存失效、字典更新和解析器升级均不得改写业务历史。
