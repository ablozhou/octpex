# 多 Agent 协同博客调研、起草、多轮评审与共享卷发布示例

[English](README.md)

本示例展示一个基于 Octpex 分布式智能体底座的 5 腕足内容工业化生产协同流水线：

```mermaid
%%{init: {
  "themeVariables": {
    "background": "transparent",
    "mainBkg": "transparent",
    "subGraphBkg": "transparent",
    "clusterBkg": "transparent",
    "edgeLabelBackground": "transparent"
  },
  "themeCSS": ".edgeLabel, .edgeLabel span, .edgeLabel div { background-color: transparent !important; } .edgeLabel rect { fill: transparent !important; opacity: 0 !important; }"
}}%%
flowchart TD
    classDef default fill:none;

    TOPIC(["给定技术主题"]) --> ARM1["Arm 1: 资料检索腕足 (Researcher)<br/>提取关键架构事实，写入 sub://.../research.json"]
    ARM1 --> ARM2["Arm 2: 大纲规划腕足 (Planner)<br/>生成 5 章节严谨大纲，写入 sub://.../outline.json"]
    ARM2 --> ARM3["Arm 3: 撰写起草腕足 (Writer)<br/>根据大纲起草全文，保存至 sub://.../draft.md"]

    ARM3 --> ARM4{"Arm 4: 监督质检腕足 (Critic)<br/>Gate 2/3 客观指标校验"}

    ARM4 -->|"质检未通过 (提供修改意见)"| ARM3
    ARM4 -->|"质检通过 (98/100 分)"| ARM5["Arm 5: 发布归档腕足 (Publisher)<br/>注入 YAML FrontMatter，写入共享目录 /data/blog"]

    ARM5 --> OUTPUT[("共享目录 /data/blog/<br/>blog_xxx.md")]

    style ARM1 fill:none,stroke-width:1.5px;
    style ARM2 fill:none,stroke-width:1.5px;
    style ARM3 fill:none,stroke-width:1.5px;
    style ARM5 fill:none,stroke-width:1.5px;
```

### 5 腕足协同分工

1. **资料检索腕足 (Researcher)**：围绕给定技术主题检索核心事实与架构要点，写入 `sub://{session}/research.json`；
2. **大纲规划腕足 (Planner)**：将调研结果梳理为严密的 5 章节大纲，写入 `sub://{session}/outline.json`；
3. **撰写起草腕足 (Writer)**：根据大纲与历次质检反馈起草 Markdown 全文，保存至 `sub://{session}/draft.md`；
4. **监督质检腕足 (Critic)**：执行 Gate 2/3 客观指标校验（字数、技术深度与必选关键词）。第 1 轮打回重修并提供具体改进建议；第 2 轮打出 98 分验收通过；
5. **发布归档腕足 (Publisher)**：注入标准 YAML FrontMatter 元数据，直接写入共享目录或存储卷 `/data/blog/`。

---

## 1. 本地直接运行（零代码通用腕足拓扑）

5 个边缘腕足完全由 [blog_mesh.yaml](blog_mesh.yaml) 与各自目录下的 `arm.yaml` + `SKILL.md` 自动实例化，无需任何 Python 或 Go 腕足实现代码：

```bash
go run ./cmd/octpex run -config examples/blog_publish_mesh/blog_mesh.yaml
```

启动后即可通过 `http://localhost:8080` 向 `research-topic`、`plan-outline`、`draft-article`、`review-article`、`publish-article` 派发任务；`arm-blog-publisher` 会通过内置的 `write_file` 工具将最终文章写入 `./output/blog`。

---

## 2. 在 Kubernetes 集群中以任务运行

> **前置条件：** 请先参考 [Kubernetes 多 Agent 部署指引](../../docs/k8s_multi_agent_guide_cn.md) 部署好多智能体集群（如执行 `kubectl apply -f deploy/k8s/all-in-one.yaml` 并确认 Pod 正常运行）。

将 Job 编排清单提交到 Kubernetes：

```bash
kubectl apply -f examples/blog_publish_mesh/k8s-job.yaml
```

追踪 5 智能体协作与多轮修订的实时日志：

```bash
kubectl logs -n octpex-system job/octpex-blog-publishing-job -f
```

清理实验任务：

```bash
kubectl delete -f examples/blog_publish_mesh/k8s-job.yaml
```
