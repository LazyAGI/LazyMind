import { ApartmentOutlined, EditOutlined, BookOutlined, FileSearchOutlined, ReadOutlined } from "@ant-design/icons";
import { useEffect, useState } from "react";
import type { ApiCoreDatasetsDatasetDocumentsDocumentPaperQuestionsPost200ResponseData as Suggestions } from "@/api/generated/core-client";
import { axiosInstance, BASE_URL } from "@/components/request";

type Card = readonly [title: string, description: string, question: string];
type Pair = readonly [Card, Card];
type PaperType = Suggestions["paper_type"];

const questionIcons = [ReadOutlined, ApartmentOutlined, BookOutlined, FileSearchOutlined];

const overview: Record<"zh" | "en", Pair> = {
  zh: [
    ["研究内容概览", "概括研究问题、总体思路与主要贡献", "作者研究的是什么问题？请先概括主要结论或贡献，再说明研究对象、总体思路，以及这项工作为什么值得关注。"],
    ["核心概念与观点", "梳理关键概念、主要观点及其关系", "理解这篇论文需要掌握哪些核心概念？请围绕作者的主要观点，说明这些概念之间的关系。本文特有的术语、缩写或分类请在首次出现时解释其含义和作用。"],
  ],
  en: [
    ["Research overview", "The question, approach and main contribution", "What question do the authors address? Start with the main conclusion or contribution, then explain what they studied, how they approached it and why it matters."],
    ["Core concepts and ideas", "The key concepts and how they relate", "Which concepts are essential to understanding this paper? Explain how they relate to the authors’ main ideas. Introduce paper-specific terms, abbreviations or categories where they first appear."],
  ],
};

const fallback: Record<"zh" | "en", Record<PaperType, Pair>> = {
  zh: {
    empirical: [
      ["研究如何开展", "了解研究对象、研究设计与整体过程", "这项研究是如何开展的？请结合文中实际使用的数据、样本、输入输出或关键变量，说明研究设计、主要方法及各步骤之间的关系。"],
      ["结果说明了什么", "梳理主要结果及其对结论的支持", "哪些数据、结果或对比最能支撑论文的主要结论？请说明最重要的发现是什么，以及这一结论在什么条件下成立。"],
    ],
    review: [
      ["研究证据如何比较", "了解比较维度、评估方式与证据差异", "作者从哪些维度组织和比较已有研究？请结合文中的代表性研究，说明它们在评估方式、研究结果或适用条件上有哪些重要差异。"],
      ["领域形成哪些判断", "梳理主要共识、趋势、争议与研究空白", "综合已有研究，作者对这个领域形成了哪些主要判断？请围绕文中重点讨论的共识、分歧或发展趋势，说明哪些问题值得继续研究。"],
    ],
    theory: [
      ["论证如何展开", "理解基本前提、核心命题与推理过程", "作者从哪些定义、前提或已有观点出发？请梳理从前提到核心命题的关键推理步骤，说明每一步如何支撑下一步。"],
      ["观点解释了什么", "了解解释范围、新增认识与适用条件", "该理论或观点主要解释了什么问题？与已有解释相比，它带来了哪些新的认识，这些认识适用于哪些情况？"],
    ],
    qualitative: [
      ["材料如何分析", "了解研究对象、材料来源与分析过程", "作者研究了哪些对象或案例，在什么情境下收集了哪些材料？请结合文中的做法，说明作者如何整理、分析这些材料并识别主要主题。"],
      ["案例说明了什么", "梳理关键证据、主要发现与适用情境", "案例或材料支持了哪些主要发现？请选择有代表性的证据，说明它如何支撑作者的判断，以及哪些情境因素影响对该结论的理解。"],
    ],
    unknown: [
      ["论文如何展开", "了解研究过程或整体论证结构", "作者围绕核心问题，依次开展了哪些研究、分析或论证？请按本文实际采用的方式，梳理其中的关键步骤及其联系。"],
      ["结论依据是什么", "梳理主要材料、论据及其与结论的关系", "论文的主要结论分别由哪些材料、数据、案例或论据支撑？请选择对结论最重要的依据，说明它与对应结论之间的关系。"],
    ],
  },
  en: {
    empirical: [
      ["Study design", "How the authors carried out the study", "How was the study conducted? Use the data, samples, inputs, outputs or variables in the paper to explain the design and how the steps fit together."],
      ["Interpreting the results", "How the results support the conclusions", "Which data, comparisons or results best support the main conclusion? Explain the most important finding and the conditions under which it holds."],
    ],
    review: [
      ["Comparing the evidence", "How studies differ in evaluation and scope", "How do the authors organize and compare previous studies? Use examples from the review to explain important differences in evaluation, findings or applicability."],
      ["Where the field stands", "Agreement, trends and open questions", "What judgments do the authors draw from the literature? Explain the areas of agreement, disagreement or emerging trends they emphasize and the open questions these raise."],
    ],
    theory: [
      ["Following the argument", "From premises to the central proposition", "Which definitions, premises or earlier views do the authors start from? Trace the reasoning to the central proposition, showing how each step supports the next."],
      ["Explanatory scope", "What the account explains and where it applies", "What does this theoretical account explain? Compare it with earlier explanations and describe the conditions where its new insights apply."],
    ],
    qualitative: [
      ["Analyzing the material", "Sources, setting and analysis", "Which cases or participants did the authors study? Describe the setting, material they collected and how they analyzed it to identify the main themes."],
      ["What the cases reveal", "Evidence, findings and context", "Which findings do the cases or materials support? Explain how a representative piece of evidence supports a judgment and how the context shapes its interpretation."],
    ],
    unknown: [
      ["How the paper unfolds", "Follow the study or argument", "How do the authors develop their investigation or argument? Trace the key steps they actually take and explain how those steps connect."],
      ["Evidence for conclusions", "Connect source material to the conclusions", "What materials, data, cases or arguments support the main conclusions? Choose the most important evidence and explain how it supports the corresponding conclusion."],
    ],
  },
};

export default function PaperQuestions({datasetId, documentId, language, ready, onPrepare}: {
  datasetId: string; documentId: string; language: "zh" | "en"; ready?: boolean; onPrepare: (question: string) => void;
}) {
  const scope = JSON.stringify([datasetId, documentId, language, ready]);
  const [loaded, setLoaded] = useState<{scope: string; data: Suggestions}>();
  useEffect(() => {
    let current = true;
    const url = `${BASE_URL}/api/core/datasets/${encodeURIComponent(datasetId)}/documents/${encodeURIComponent(documentId)}/paper-questions`;
    const load = async () => {
      try {
        const response = await axiosInstance.post<{data: Suggestions}>(url, {}, { params: {language}, silentError: true } as never);
        if (current && response?.data?.data) setLoaded({scope, data: response.data.data});
      } catch {
        // Keep all four editable prompts available when the service is unavailable.
      }
    };
    if (ready !== undefined) void load();
    return () => { current = false; };
  }, [datasetId, documentId, language, ready, scope]);

  const data = loaded?.scope === scope ? loaded.data : undefined;
  const defaults = fallback[language][data?.paper_type ?? "unknown"] ?? fallback[language].unknown;
  const generated = data?.questions ?? [];
  const deep: Card[] = generated.map(q => [q.title, q.description, q.question]);
  if (deep.length === 0) deep.push(...defaults);
  else if (deep.length === 1) deep.push(defaults[generated[0].angle === "process" ? 1 : 0]);
  return <section className="paper-assistant-welcome">
    <h2>{language === "zh" ? "从关键问题读懂论文" : "Understand the paper through key questions"}</h2>
    <p>{language === "zh" ? "先建立整体认识，再深入核心概念、方法与证据。" : "Start with the big picture, then explore the concepts, approach and evidence."}</p>
    <div className="paper-assistant-prompts">
      {[...overview[language], ...deep].map(([title, description, question], index) => {
        const Icon = questionIcons[index] || ReadOutlined;
        return <button type="button" key={title} onClick={() => onPrepare(question)}>
          <span className="paper-question-icon" aria-hidden><Icon /></span>
          <span className="paper-question-copy"><strong>{title}</strong><span>{description}</span></span>
          <EditOutlined className="paper-question-edit" aria-hidden />
        </button>;
      })}
    </div>
  </section>;
}
