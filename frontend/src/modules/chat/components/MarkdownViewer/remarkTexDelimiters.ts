import type { Code, Construct, Extension, Tokenizer } from "micromark-util-types";

// These are the tokens consumed by remark-math's Markdown compiler.
declare module "micromark-util-types" {
  interface TokenTypeMap {
    mathFlow: "mathFlow";
    mathFlowFence: "mathFlowFence";
    mathFlowValue: "mathFlowValue";
    mathText: "mathText";
    mathTextSequence: "mathTextSequence";
    mathTextData: "mathTextData";
  }
}

const backslash = 92;
const lineEnding = (code: Code) => code === -5 || code === -4 || code === -3;
const space = (code: Code) => code === 32 || code === -2 || code === -1;

function texMath(display: boolean): Construct {
  const open = display ? 91 : 40; // [ or (
  const close = display ? 93 : 41; // ] or )
  const math = display ? "mathFlow" : "mathText";
  const fence = display ? "mathFlowFence" : "mathTextSequence";
  const value = display ? "mathFlowValue" : "mathTextData";

  const closing: Construct = {
    partial: true,
    tokenize(effects, ok, nok) {
      return code => {
        effects.enter(fence);
        effects.consume(code);
        return delimiter;
      };
      function delimiter(code: Code) {
        if (code !== close) return nok(code);
        effects.consume(code);
        if (display) return endOfLine;
        effects.exit(fence);
        return ok;
      }
      function endOfLine(code: Code) {
        if (!space(code)) {
          if (code !== null && !lineEnding(code)) return nok(code);
          effects.exit(fence);
          return ok(code);
        }
        effects.consume(code);
        return endOfLine;
      }
    },
  };

  const tokenize: Tokenizer = function (effects, ok, nok) {
    let hasContent = false;
    let valueOpen = false;
    return start;

    function start(code: Code) {
      effects.enter(math);
      effects.enter(fence);
      effects.consume(code);
      return openingDelimiter;
    }
    function openingDelimiter(code: Code) {
      if (code !== open) return nok(code);
      effects.consume(code);
      effects.exit(fence);
      return body;
    }
    function body(code: Code) {
      if (code === null || (!display && lineEnding(code))) return nok(code);
      if (lineEnding(code)) {
        endValue();
        effects.enter("lineEnding");
        effects.consume(code);
        effects.exit("lineEnding");
        return body;
      }
      if (code === backslash) return effects.check(closing, end, escaped)(code);
      startValue();
      if (!space(code)) hasContent = true;
      effects.consume(code);
      return body;
    }
    function startValue() {
      if (!valueOpen) effects.enter(value);
      valueOpen = true;
    }
    function endValue() {
      if (valueOpen) effects.exit(value);
      valueOpen = false;
    }
    function escaped(code: Code) {
      startValue();
      hasContent = true;
      effects.consume(code);
      return escapedCharacter;
    }
    function escapedCharacter(code: Code) {
      // A new opener gives this unpaired opener back to Markdown.
      if (code === open) return nok(code);
      if (code !== backslash) return body(code);
      effects.consume(code);
      return body;
    }
    function end(code: Code) {
      if (!hasContent) return nok(code);
      endValue();
      effects.enter(fence);
      effects.consume(code);
      return closingDelimiter;
    }
    function closingDelimiter(code: Code) {
      effects.consume(code);
      effects.exit(fence);
      effects.exit(math);
      return ok;
    }
  };

  return { name: display ? "texMathFlow" : "texMathText", tokenize };
}

// Reuse remark-math's mdast handlers. Micromark invokes these constructs only
// in Markdown flow or text, so code and link destinations keep their own grammar.
const extension: Extension = { flow: { [backslash]: texMath(true) }, text: { [backslash]: texMath(false) } };

export default function remarkTexDelimiters(this: { data(): { micromarkExtensions?: Extension[] } }) {
  const data = this.data();
  (data.micromarkExtensions ??= []).push(extension);
}
