import { describe, expect, it } from "vitest";
import { getTopicExplainerAnswer } from "./topicExplainerAnswer";

describe("getTopicExplainerAnswer", () => {
  const publication = ["~~~~html", '<html data-lazymind-topic-explainer><body><tp>literal</tp></body></html>', "~~~~"].join("\n");
  const round = '<tp id="search">Searching</tp><trp id="search">Found the source</trp>';

  it("uses only the final answer after multiple completed tool stages", () => {
    const raw_delta = "First note" + round + "\nSecond note" + round + "\nFinal answer";
    expect(getTopicExplainerAnswer({raw_delta, delta: "First note\nSecond note\nFinal answer"})).toBe("Final answer");
  });

  it("preserves a published HTML fence when a later tool round starts", () => {
    const raw_delta = publication + '\n\nChecking the rendered result<tp id="check">checking';
    expect(getTopicExplainerAnswer({raw_delta})).toBe(publication);
  });

  it("keeps fenced and inline examples out of the tool stream", () => {
    const raw_delta = round + '\n\nUse `<tp>` inside the example.\n\n' + publication;
    expect(getTopicExplainerAnswer({raw_delta})).toBe('Use `<tp>` inside the example.\n\n' + publication);
  });

  it("keeps an unpaired literal tag in a final answer but hides an incomplete identified tool preview", () => {
    expect(getTopicExplainerAnswer({raw_delta: round + "\nThe tag is <tp>."})).toBe("The tag is <tp>.");
    expect(getTopicExplainerAnswer({raw_delta: 'Preparing<tp id="next"'})).toBe("");
  });

  it("removes a duplicate receipt when a structured question is present", () => {
    const raw_delta = round + "\nQuestion sent to user (ask_id=question-1). Waiting for answer on next turn.";
    expect(getTopicExplainerAnswer({raw_delta, ask_pending: {ask_id: "question-1"}})).toBe("");
  });
});
