import { useState } from "react";
import { Button, Checkbox, Form, Input, InputNumber, Modal, Select } from "antd";
import { FileTextOutlined } from "@ant-design/icons";
import { getLocalizedErrorMessage } from "@/components/request";

export type ExplainerRoute = "harness" | "harness_draft";

interface Brief {
  topic: string;
  includePaper: boolean;
  material?: string;
  approvedScript?: string;
  route: ExplainerRoute;
  style: string;
  audience?: string;
  minutes: number;
  focus?: string;
}

export default function ExplainerBrief({ zh, disabled, paperReady, onGenerate }: {
  zh: boolean;
  disabled: boolean;
  paperReady: boolean;
  onGenerate: (route: ExplainerRoute, text: string, minutes: number, includePaper: boolean, approvedScript?: string) => Promise<boolean>;
}) {
  const [open, setOpen] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [form] = Form.useForm<Brief>();
  const styles = [
    { value: "auto", label: zh ? "根据主题和材料决定" : "Choose for this topic" },
    { value: "storytelling", label: zh ? "从一个真实案例讲起" : "Tell one real-world story" },
    { value: "overview", label: zh ? "系统全览" : "Give a broad overview" },
    { value: "mechanism", label: zh ? "讲透一个机制" : "Explain one mechanism in depth" },
    { value: "decision", label: zh ? "围绕一个决策比较方案" : "Compare options for a decision" },
  ];
  const title = zh ? "生成技术讲解" : "Create technical explainer";
  const submit = async ({ route, topic, style, audience, minutes, focus, material, includePaper, approvedScript }: Brief) => {
    if (disabled || submitting) return;
    const styleLabel = styles.find(option => option.value === style)!.label;
    const brief = [
      zh ? `请围绕「${topic.trim()}」生成一份可独立打开的 HTML 技术讲解。` : `Create a standalone HTML technical explainer about “${topic.trim()}”.`,
      zh ? `讲述风格：${styleLabel}` : `Style: ${styleLabel}`,
      zh ? `目标讲述时长：${minutes} 分钟` : `Target speaking time: ${minutes} minutes`,
      audience?.trim() && (zh ? `听众：${audience.trim()}` : `Audience: ${audience.trim()}`),
      focus?.trim(),
      approvedScript?.trim() && (zh ? "保留所附分段定稿的顺序、段标题和口述原文。" : "Preserve the supplied section order, titles and approved narration verbatim."),
      material?.trim() && (zh ? `补充材料：\n${material.trim()}` : `Additional material:\n${material.trim()}`),
    ].filter(Boolean).join("\n");
    setError("");
    setSubmitting(true);
    try {
      if (await onGenerate(route, brief, minutes, includePaper && paperReady, approvedScript?.trim() || undefined)) setOpen(false);
      else setError(zh ? "未发送。请等待当前回复结束后重试。" : "Could not send. Wait for the current response to finish and try again.");
    } catch (cause) {
      setError(getLocalizedErrorMessage(cause));
    } finally {
      setSubmitting(false);
    }
  };
  return <>
    <Button aria-label={title} type="link" size="small" icon={<FileTextOutlined />} disabled={disabled} onClick={() => { setError(""); setOpen(true); }}>{title}</Button>
    <Modal title={title} open={open} onCancel={() => setOpen(false)}
      okText={zh ? "生成 HTML" : "Generate HTML"} cancelText={zh ? "取消" : "Cancel"}
      onOk={() => form.submit()} confirmLoading={submitting} okButtonProps={{ disabled }}>
      <Form form={form} layout="vertical" onFinish={submit} initialValues={{ route: "harness", style: "auto", minutes: 15, includePaper: false }}>
        <Form.Item name="topic" label={zh ? "想讲什么主题？" : "What would you like to explain?"}
          rules={[{ required: true, whitespace: true, message: zh ? "请输入讲解主题" : "Enter a topic" }]}>
          <Input autoFocus placeholder={zh ? "例如，为什么短作业优先能降低平均等待时间？" : "e.g. Why does shortest-job-first reduce average waiting time?"} />
        </Form.Item>
        <Form.Item name="style" label={zh ? "本次讲述的风格" : "Style of this talk"}><Select options={styles} /></Form.Item>
        <Form.Item name="audience" label={zh ? "讲给谁听" : "Audience"}><Input placeholder={zh ? "例如，熟悉推理服务的工程师" : "e.g. engineers who work on inference services"} /></Form.Item>
        <Form.Item name="minutes" label={zh ? "目标时长（分钟）" : "Target duration (minutes)"} rules={[{ required: true }, { type: "integer", min: 1 }]}>
          <InputNumber min={1} precision={0} />
        </Form.Item>
        <Form.Item name="focus" label={zh ? "讲述重点" : "Focus"}>
          <Input.TextArea autoSize={{ minRows: 2, maxRows: 6 }} />
        </Form.Item>
        <Form.Item name="material" label={zh ? "补充材料（可选）" : "Additional material (optional)"}>
          <Input.TextArea autoSize={{ minRows: 2, maxRows: 6 }} />
        </Form.Item>
        <details style={{ marginBottom: 20 }}>
          <summary style={{ cursor: "pointer" }}>{zh ? "保留定稿原文（可选）" : "Preserve an approved script (optional)"}</summary>
          <Form.Item name="approvedScript" label={zh ? "分段口述定稿" : "Approved narration"}
            extra={zh ? "每段用「## 标题」开头，下一行写口述正文。讲者备注会保留各段原文。" : "Start each section with ## followed by its title. Put the exact narration on the following lines."}
            rules={[{ validator: async (_, value?: string) => {
              if (!value?.trim()) return;
              const parts = value.trim().split(/^##[ \t]+[^\s][^\n]*$/m);
              if (parts[0] || parts.length < 2 || parts.slice(1).some(part => !part.trim())) {
                throw new Error(zh ? "请为每段填写 ## 标题 和口述正文" : "Provide a ## heading and narration for each section");
              }
            } }]}>
            <Input.TextArea autoSize={{ minRows: 4, maxRows: 10 }} />
          </Form.Item>
        </details>
        <Form.Item name="includePaper" valuePropName="checked">
          <Checkbox disabled={!paperReady}>{zh ? "使用当前论文作为参考" : "Use the current paper as a reference"}</Checkbox>
        </Form.Item>
        <Form.Item name="route" label={zh ? "生成方式" : "Generation approach"}>
          <Select options={[
            { value: "harness", label: zh ? "直接创作" : "Direct authoring" },
            { value: "harness_draft", label: zh ? "先写讲解稿，再生成 HTML" : "Draft the talk, then generate HTML" },
          ]} />
        </Form.Item>
      </Form>
      {error && <p role="alert">{error}</p>}
    </Modal>
  </>;
}
