# lens-qs — 无纸化检验台账 v2

表单先登记总量和样品类型，再随生产进度登记订单批次。表单显示待分配量，配额归零后自动闭合。每批正常检验按绑定路线填报，ARC 后的 DMC+CNC+LOGO 和量测共用本批 ARC 合格产出，OQC+包装承接 DMC+CNC+LOGO 的合格量。

正常检验和抽检共用订单批次候选，分别维护人员候选，并在各自工序组内递增发放拆分检验批次号。保存即生效，内容版本与操作历史可查。表单和订单批次均提供当前检验进度、数量校验、统计与时点追溯。工序合格率目标可按一个或多个完整图纸类型配置。

以下文档定义 v2 的业务、系统设计和接口。审阅顺序为需求、功能、字段、系统设计和 API。

| 文档 | 内容 |
|---|---|
| [需求](docs/requirements.md) | 业务边界、场景、统计规则与验收 |
| [功能说明](docs/features.md) | 操作场景、录入/更正/取消、查询与计划能力 |
| [字段目录](docs/fields.md) | 全部纸面栏目、样品字段、37×3缺陷、数量变化与留痕 |
| [系统设计](docs/design.md) | 数据模型、状态、事务、并发、统计与历史回放 |
| [公共设计](docs/common-design.md) | 账户、字典、模板、解析、安全、备份及性能要求 |
| [API契约](docs/api.md) | 各端点的输入输出、分页、错误、幂等及调用流程 |
| [样品参考资料](docs/reference-data.md) | 29 项完整图纸、样品字段及辅助解析 |
| [表单号登记与工序合格率目标](docs/form-registration-and-pass-rate-targets.md) | `0012` 阶段的改造范围及验收场景 |
| [登记与目标验收记录](docs/form-registration-verification.md) | 本机装配、HTTP 验收和后端测试结果 |
| [订单批次登记与检验追溯实施计划](docs/order-batch-registration-plan.md) | 订单批次登记规则、实施步骤和验收 |

人员候选、拆分发号和量测分流的阶段记录见[检验填报实施计划](docs/inspection-entry-and-measurement-plan.md)。

当前后端结构版本为 `0018`，默认监听 `:8080`。日常开发、独立库装配、数据库升级及联调方法见[后端说明](backend/README.md)。

本仓库的开发基线涵盖后端、数据库迁移和 API 契约。前端部署源的使用范围见[入口与发布来源](docs/deployment.md#入口与发布来源)。

阶段节点见[项目历史](docs/history.md)，早期计划和验证记录见[归档](archive/2026-11-06/README.md)。2026-11-19 发布环境位于 `/data/deployments/lens-qs`，使用 PostgreSQL 16。发布入口、运维方法及本轮切换准备见[部署说明](docs/deployment.md)。域名、HTTPS、恢复指标和质量记录保留期待确认。

Go 后端采用模块化单体，维护 SQLite 和 PostgreSQL 两套结构。检验单列表支持 XLSX 导出。CSV、打印和历史台账导入列为低优先级计划能力。
