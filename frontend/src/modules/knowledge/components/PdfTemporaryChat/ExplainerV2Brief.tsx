import { useState } from "react";
import { Button, Checkbox, Form, Input, InputNumber, Modal, Radio, Select, type RadioChangeEvent } from "antd";
import type { FormListFieldData, FormListOperation } from "antd/es/form/FormList";
import { FileTextOutlined } from "@ant-design/icons";
import { getLocalizedErrorMessage } from "@/components/request";

const DEFAULT_LEVEL = "该专业大学本科已毕业水平";

interface V2Input {
  topic: string;
  purpose?: string;
  minutes: number;
  takeaways?: string;
  style: string;
  role?: string;
  background?: string;
  level?: string;
  known?: string;
  unknown?: string;
  sources?: { title: string; text: string }[];
  includePaper?: boolean;
  runId: string;
  slideId: string;
  instruction: string;
}

export interface V2DocumentOptions {
  technical_explainer: "harness_v2";
  duration_minutes?: number;
  explainer_brief?: {
    topic: string;
    purpose: string;
    duration_minutes: number;
    takeaways: string[];
    audience: { role: string; background: string; knowledge_level: string; known: string[]; unknown: string[] };
    style: string;
    sources: { id: string; title: string; text: string }[];
    delivery: { offline: true; notes: true; appendix: true };
  };
  explainer_resume_run_id?: string;
  explainer_revision?: { run_id: string; slide_id: string; instruction: string };
}

const lines = (text = "") => text.split(/\r?\n/).map(line => line.trim()).filter(Boolean);

export default function ExplainerV2Brief({ zh, disabled, paperReady, onGenerate }: {
  zh: boolean;
  disabled: boolean;
  paperReady: boolean;
  onGenerate: (text: string, includePaper: boolean, options: V2DocumentOptions) => Promise<boolean>;
}) {
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<"create" | "revise" | "resume">("create");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [form] = Form.useForm<V2Input>();
  const label = (cn: string, en: string) => zh ? cn : en;
  const title = label("生成技术讲解-v2", "Create technical explainer-v2");
  const submit = async (v: V2Input) => {
    if (busy || disabled) return;
    const options: V2DocumentOptions = { technical_explainer: "harness_v2" };
    let message: string;
    if (mode === "resume") {
      options.explainer_resume_run_id = v.runId.trim();
      message = label(`恢复技术讲解运行 ${v.runId.trim()}`, `Resume explainer run ${v.runId.trim()}`);
    } else if (mode === "revise") {
      options.explainer_revision = { run_id: v.runId.trim(), slide_id: v.slideId.trim(), instruction: v.instruction.trim() };
      message = label(`修改讲解中的 ${v.slideId.trim()}：${v.instruction.trim()}`, `Revise ${v.slideId.trim()}: ${v.instruction.trim()}`);
    } else {
      options.duration_minutes = v.minutes;
      options.explainer_brief = {
        topic: v.topic.trim(), purpose: v.purpose?.trim() || "", duration_minutes: v.minutes,
        takeaways: lines(v.takeaways), style: v.style,
        audience: { role: v.role?.trim() || "", background: v.background?.trim() || "", knowledge_level: v.level?.trim() || DEFAULT_LEVEL,
          known: lines(v.known), unknown: lines(v.unknown) },
        sources: (v.sources || []).map((s, i) => ({ id: `source-${i + 1}`, title: s.title.trim(), text: s.text.trim() })),
        delivery: { offline: true, notes: true, appendix: true },
      };
      message = label(`生成技术讲解：${v.topic.trim()}`, `Create a technical explainer about ${v.topic.trim()}`);
    }
    setBusy(true);
    setError("");
    try {
      if (await onGenerate(message, mode === "create" && !!v.includePaper && paperReady, options)) setOpen(false);
      else setError(label("未能发送，请在当前回复结束后重试。", "Could not send. Retry when the current response finishes."));
    } catch (cause) {
      setError(getLocalizedErrorMessage(cause));
    } finally {
      setBusy(false);
    }
  };
  const required = [{ required: true, whitespace: true, message: label("请填写此项", "Complete this field") }];
  const multi = { minRows: 2, maxRows: 5 };
  const maxCharacters = (limit: number) => ({ validator: async (_: unknown, value?: string) => {
    if (Array.from(value || "").length > limit) {
      throw new Error(label(`最多可填 ${limit.toLocaleString()} 个字符`, `Use at most ${limit.toLocaleString()} characters`));
    }
  } });
  return <>
    <Button aria-label={title} type="link" size="small" icon={<FileTextOutlined />} disabled={disabled} onClick={() => { setError(""); setOpen(true); }}>{title}</Button>
    <Modal title={title} open={open} onCancel={() => setOpen(false)} onOk={() => form.submit()}
      okText={mode === "resume" ? label("继续生成", "Resume generation") : mode === "revise" ? label("应用局部修订", "Apply targeted revision") : label("生成 HTML", "Generate HTML")} cancelText={label("取消", "Cancel")}
      confirmLoading={busy} okButtonProps={{ disabled }} styles={{ body: { maxHeight: "65vh", overflowY: "auto", paddingInline: 2 } }}>
      <Radio.Group style={{ marginBottom: 16 }} value={mode} onChange={(e: RadioChangeEvent) => { setMode(e.target.value); setError(""); }}>
        <Radio.Button value="create">{label("新建讲解", "New explainer")}</Radio.Button>
        <Radio.Button value="revise">{label("修订已有讲解的一页", "Revise one slide")}</Radio.Button>
        <Radio.Button value="resume">{label("恢复中断讲解", "Resume an interrupted run")}</Radio.Button>
      </Radio.Group>
      <Form layout="vertical" form={form} onFinish={submit} initialValues={{ minutes: 15, style: "auto", level: DEFAULT_LEVEL, includePaper: false }}>
        {mode !== "create" ? <>
          <Form.Item label={label("原讲解运行 ID", "Original run ID")} name="runId" extra={label("填写该讲解的运行编号，可在讲解或运行消息中复制。", "Copy the run ID from the explainer or its run message.")} rules={required}><Input /></Form.Item>
          {mode === "revise" && <>
          <Form.Item label={label("要修改的页面 ID", "Slide ID")} name="slideId"
            extra={label("以这一页为修订目标。涉及共同概念或结论时，会同步检查相关页面并修正发现的问题。", "This slide is the revision target. Slides that rely on the same concept or conclusion are checked and corrected where needed.")} rules={required}><Input /></Form.Item>
          <Form.Item label={label("这一页要怎样改？", "What should change on this slide?")} name="instruction" rules={required}><Input.TextArea autoSize={multi} /></Form.Item>
          </>}
        </> : <>
          <Form.Item label={label("讲解主题", "Topic")} name="topic" rules={[...required, maxCharacters(4000)]}><Input autoFocus /></Form.Item>
          <Form.Item label={label("讲述目的", "Purpose")} name="purpose"><Input placeholder={label("例如，让新同事能定位一次缓存未命中", "e.g. Help new teammates diagnose a cache miss")} /></Form.Item>
          <Form.Item label={label("听众需要带走什么？（每行一项）", "Takeaways (one per line)")} name="takeaways"><Input.TextArea autoSize={multi} /></Form.Item>
          <Form.Item label={label("目标时长（分钟）", "Target duration (minutes)")} name="minutes" rules={[{ required: true }, { type: "integer", min: 1, max: 60, message: label("请输入 1 到 60 的整数", "Enter a whole number from 1 to 60") }]}>
            <InputNumber min={1} max={60} precision={0} />
          </Form.Item>
          <Form.Item label={label("讲述风格", "Talk style")} name="style"><Select options={[
            { value: "auto", label: label("根据内容决定", "Choose for this topic") },
            { value: "storytelling", label: label("从一个实际案例讲起", "Tell one real-world story") },
            { value: "mechanism", label: label("讲透一个机制", "Explain one mechanism in depth") },
            { value: "overview", label: label("系统全览", "Give a broad overview") },
            { value: "decision", label: label("围绕决策比较方案", "Compare options for a decision") },
          ]} /></Form.Item>
          <Form.Item label={label("听众角色", "Audience role")} name="role"><Input /></Form.Item>
          <Form.Item label={label("默认知识水平", "Audience knowledge level")} name="level" extra={label("可按实际听众调整。留空时使用该专业大学本科已毕业水平。", "Leave blank to use the level of a graduate of an undergraduate program in this field.")}><Input /></Form.Item>
          <details style={{ marginBottom: 16 }}><summary>{label("补充听众背景", "Add audience background")}</summary>
            <Form.Item label={label("专业或工作背景", "Professional background")} name="background"><Input /></Form.Item>
            <Form.Item label={label("听众已知（每行一项）", "Known concepts (one per line)")} name="known"><Input.TextArea autoSize={multi} /></Form.Item>
            <Form.Item label={label("需要讲清（每行一项）", "Unfamiliar concepts (one per line)")} name="unknown"><Input.TextArea autoSize={multi} /></Form.Item>
          </details>
          <Form.List name="sources">{(fields: FormListFieldData[], { add, remove }: FormListOperation) => <>
            {fields.map(field => <div key={field.key}>
              <Form.Item name={[field.name, "title"]} label={label(`材料 ${field.name + 1} 标题`, `Source ${field.name + 1} title`)} rules={required}><Input /></Form.Item>
              <Form.Item name={[field.name, "text"]} label={label("材料内容", "Source text")} rules={[...required, maxCharacters(200000)]}><Input.TextArea autoSize={multi} /></Form.Item>
              <Button type="link" onClick={() => remove(field.name)}>{label("移除材料", "Remove source")}</Button>
            </div>)}
            <Button disabled={fields.length >= 8} onClick={() => add()}>{fields.length >= 8
              ? label("已添加 8 份参考材料", "8 sources added") : label("添加参考材料", "Add a source")}</Button>
          </>}</Form.List>
          <Form.Item name="includePaper" valuePropName="checked"><Checkbox disabled={!paperReady}>{label("使用当前论文作为参考", "Use the current paper as a reference")}</Checkbox></Form.Item>
        </>}
      </Form>
      {error && <p role="alert">{error}</p>}
    </Modal>
  </>;
}
