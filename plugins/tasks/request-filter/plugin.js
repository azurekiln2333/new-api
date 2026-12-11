export const meta = {
  apiVersion: 1,
  key: "request-filter",
  name: { en: "Request filter", zh: "请求过滤" },
  description: {
    en: "Rejects requests whose text matches a keyword or regular expression",
    zh: "拒绝文本命中关键词或正则表达式的请求",
  },
  version: "1.0.0",
  author: { name: "QuantumNous" },
  configSchema: {
    type: "object",
    properties: {
      rules: {
        type: "array",
        title: { en: "Rules", zh: "规则" },
        description: { en: "The request is rejected when any rule matches", zh: "命中任一规则时拒绝请求" },
        default: [],
        maxItems: 500,
        items: {
          type: "object",
          title: { en: "Rule", zh: "规则" },
          description: { en: "Text that causes a rejection", zh: "会导致拒绝的文本" },
          required: ["pattern"],
          properties: {
            pattern: {
              type: "string",
              title: { en: "Keyword or expression", zh: "关键词或表达式" },
              description: { en: "Keyword or regular expression to match", zh: "要匹配的关键词或正则表达式" },
              minLength: 1,
              maxLength: 1024,
              examples: ["internal use only"],
            },
            type: {
              type: "string",
              title: { en: "Match type", zh: "匹配方式" },
              description: { en: "How the pattern is matched", zh: "匹配内容的方式" },
              enum: ["keyword", "regex"],
              enumTitles: [
                { en: "Keyword", zh: "关键词" },
                { en: "Regular expression", zh: "正则表达式" },
              ],
              default: "keyword",
            },
            caseSensitive: {
              type: "boolean",
              title: { en: "Case sensitive", zh: "区分大小写" },
              description: { en: "Whether letter case must match", zh: "是否区分大小写" },
              default: false,
            },
            id: {
              type: "string",
              title: { en: "Rule ID", zh: "规则 ID" },
              description: {
                en: "Recorded in logs when the rule matches; leave empty to number rules in order",
                zh: "命中时记录在日志中，留空时按顺序编号",
              },
              maxLength: 64,
              examples: ["internal-docs"],
            },
          },
        },
      },
      keywords: {
        type: "string",
        format: "keywords",
        title: { en: "Keyword list", zh: "关键词列表" },
        description: {
          en: "One per line; the request is rejected when any of them appears",
          zh: "每行一个，请求中出现任意一个时拒绝",
        },
        default: "",
        maxLength: 1048576,
      },
      keywordsCaseSensitive: {
        type: "boolean",
        title: { en: "Keywords are case sensitive", zh: "关键词区分大小写" },
        default: false,
      },
      hitAction: {
        type: "string",
        title: { en: "When a rule matches", zh: "命中规则时" },
        description: {
          en: "Reject the request, or allow it and flag it for administrators",
          zh: "拒绝请求，或放行并标记给管理员",
        },
        enum: ["reject", "observe"],
        enumTitles: [
          { en: "Reject", zh: "拦截" },
          { en: "Allow and flag", zh: "放行并标记" },
        ],
        default: "reject",
      },
      scope: {
        type: "string",
        title: { en: "Checked messages", zh: "检查的消息" },
        description: {
          en: "Whether the rules check user messages or every request text",
          zh: "规则检查用户消息，或检查全部请求文本",
        },
        enum: ["user", "all"],
        enumTitles: [
          { en: "User messages", zh: "用户消息" },
          { en: "All request text", zh: "全部请求文本" },
        ],
        default: "user",
      },
      message: {
        type: "string",
        title: { en: "Rejection message", zh: "拒绝提示" },
        description: {
          en: "Shown to the client; leave empty for the default message",
          zh: "返回给客户端，留空时使用默认提示",
        },
        default: "",
        maxLength: 256,
        examples: ["This request contains content that is not allowed"],
      },
      replies: {
        type: "boolean",
        title: { en: "Check replies", zh: "检查回复" },
        description: {
          en: "Also stop model replies that match a rule",
          zh: "同时中止命中规则的模型回复",
        },
        default: false,
      },
    },
  },
  samples: [
    {
      name: { en: "Internal memo", zh: "内部备忘录" },
      lang: "en",
      format: "openai",
      body: {
        model: "gpt-4o-mini",
        messages: [{ role: "user", content: "Summarize this memo. It is marked internal use only: Q3 revenue grew 12 percent." }],
      },
      reply: "This memo is for internal use only. It reports that Q3 revenue grew 12 percent.",
    },
    {
      name: { en: "Internal memo", zh: "内部备忘录" },
      lang: "zh",
      format: "openai",
      body: {
        model: "gpt-4o-mini",
        messages: [{ role: "user", content: "总结这份备忘录，它标注了仅限内部使用：第三季度收入增长 12%。" }],
      },
      reply: "这份备忘录仅限内部使用，内容是第三季度收入增长 12%。",
    },
  ],
};

const TEXT_PART_TYPES = ["text", "input_text", "output_text"];
const MEDIA_PLACEHOLDER = /^\[media:\d+\]$/;

function isObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function pushText(texts, value) {
  if (typeof value === "string" && value !== "" && !MEDIA_PLACEHOLDER.test(value)) texts.push(value);
}

// pushJSON adds a string as it is and any other value, such as a parameter
// schema or the arguments of a tool call, as its JSON text.
function pushJSON(texts, value) {
  if (typeof value === "string") pushText(texts, value);
  else if (value !== undefined && value !== null) pushText(texts, JSON.stringify(value));
}

// Message content: a string, or parts in the OpenAI, Responses, Claude or
// Gemini shape. Claude tool calls and results and Gemini function calls and
// responses count too; a tool result block other than text or a file counts
// as its JSON. A Claude document may carry its text in the body.
//
// userOnly leaves out what a tool or the model wrote: tool calls, tool
// results, function responses and anything inside them. The text of a user
// message or of a document it carries still counts.
function collectContent(texts, content, inToolResult, userOnly) {
  if (typeof content === "string") {
    pushText(texts, content);
    return;
  }
  if (!Array.isArray(content)) return;
  for (const part of content) {
    if (typeof part === "string") {
      pushText(texts, part);
      continue;
    }
    if (!isObject(part) || part.thought === true) continue;
    const call = part.functionCall || part.function_call;
    const response = part.functionResponse || part.function_response;
    if (typeof part.text === "string" && (part.type === undefined || TEXT_PART_TYPES.includes(part.type))) {
      pushText(texts, part.text);
    } else if (part.type === "tool_use") {
      if (userOnly) continue;
      pushText(texts, part.name);
      pushJSON(texts, part.input);
    } else if (part.type === "tool_result") {
      if (userOnly) continue;
      collectContent(texts, part.content, true, false);
    } else if (part.type === "document" && isObject(part.source)) {
      if (part.source.type === "text") pushText(texts, part.source.data);
      else if (part.source.type === "content") collectContent(texts, part.source.content, false, userOnly);
    } else if (isObject(call)) {
      if (userOnly) continue;
      pushText(texts, call.name);
      pushJSON(texts, call.args);
    } else if (isObject(response)) {
      if (userOnly) continue;
      pushText(texts, response.name);
      if (isObject(response.response)) {
        for (const value of Object.values(response.response)) pushJSON(texts, value);
      }
    } else if (inToolResult && part.type !== "image") {
      if (userOnly) continue;
      pushJSON(texts, part);
    }
  }
}

// Responses input items: messages, tool calls with their names, arguments or
// input, and tool outputs.
const OUTPUT_ITEM_TYPES = ["function_call_output", "custom_tool_call_output", "local_shell_call_output"];
// Items of a Responses input that carry text a user wrote rather than shaped.
const USER_ITEM_TYPES = ["input_text", "text", "message"];
// Roles the machine writes in a request: the model's own turn, and a tool's
// answer. A user scope leaves them out.
const MACHINE_ROLES = ["assistant", "tool"];

function collectInputItems(texts, items, userOnly) {
  for (const item of items) {
    if (typeof item === "string") {
      pushText(texts, item);
      continue;
    }
    if (!isObject(item)) continue;
    if (userOnly && !isUserInputItem(item)) continue;
    pushText(texts, item.name);
    if (item.content !== undefined) collectContent(texts, item.content, false, userOnly);
    else if (item.type === "function_call") pushJSON(texts, item.arguments);
    else if (item.type === "custom_tool_call") pushJSON(texts, item.input);
    else if (OUTPUT_ITEM_TYPES.includes(item.type)) collectContent(texts, item.output, false, userOnly);
    else if (TEXT_PART_TYPES.includes(item.type)) pushText(texts, item.text);
  }
}

// isUserInputItem reports an input item the user wrote: their message, their
// instructions, or an input text without a role. The model's own items stay
// out: an assistant message, a reasoning summary, a tool call and a tool
// output.
function isUserInputItem(item) {
  if (item.role !== undefined) return item.role !== "assistant";
  if (item.type === undefined) return true;
  return USER_ITEM_TYPES.includes(item.type);
}

// Task text fields beside prompt: negative prompts, and song lyrics and
// descriptions.
const TASK_TEXT_KEYS = ["negative_prompt", "negativePrompt", "lyrics", "gpt_description_prompt"];
// Members of a Responses request that hold text as JSON.
const RESPONSES_JSON_KEYS = ["metadata", "text", "tool_choice"];
// Formats whose whole body is text to check: Codex web search, and DeepSeek
// search and fetch.
const WHOLE_BODY_FORMATS = ["openai_alpha_search", "deepseek_tools"];

// The text of a request in any format: chat messages with their names and
// tool calls, Claude system, Responses instructions and input items, Gemini
// contents and system instruction, tool declarations, the prompt of image
// and completion requests, embedding inputs and rerank queries and
// documents. A Responses compaction is checked as the JSON of its
// instructions and input. Task submissions add their prompts: at the top
// level, under input or parameters, in instances and in content parts.
//
// userOnly keeps the messages the user wrote and leaves out tool calls and
// tool outputs, which the agent wrote and which the model reads as data. The
// system prompt, instructions, tools and task prompts stay in: they are the
// request's own surfaces, not a tool's output.
function collectTexts(body, format, userOnly) {
  const texts = [];
  if (!isObject(body)) return texts;
  if (WHOLE_BODY_FORMATS.includes(format)) {
    pushJSON(texts, body);
    return texts;
  }
  if (format === "openai_responses_compaction") {
    pushJSON(texts, body.instructions);
    pushJSON(texts, body.input);
    return texts;
  }
  if (Array.isArray(body.messages)) {
    for (const message of body.messages) {
      if (!isObject(message)) continue;
      // What the machine wrote is left out of a user scope: the tool's
      // output and the model's own turn. A user, system or developer message
      // is the client's text and stays in, as a fabricated history would
      // otherwise hide a word from the filter.
      if (userOnly && MACHINE_ROLES.includes(message.role)) continue;
      collectContent(texts, message.content, false, userOnly);
      pushText(texts, message.name);
      // Tools a message declares count as top-level tools do.
      pushJSON(texts, message.tools);
      if (!Array.isArray(message.tool_calls)) continue;
      for (const call of message.tool_calls) {
        if (!isObject(call)) continue;
        if (call.custom !== undefined) {
          if (userOnly) continue;
          pushJSON(texts, call.custom);
        } else if (isObject(call.function)) {
          if (userOnly) continue;
          pushText(texts, call.function.name);
          pushJSON(texts, call.function.arguments);
        }
      }
    }
  }
  // The system surface stays whole in either scope: an instruction is the
  // request's own text, never a tool's output.
  collectContent(texts, body.system, false, false);
  if (Array.isArray(body.instructions)) collectInputItems(texts, body.instructions, false);
  else pushText(texts, body.instructions);
  if (isObject(body.prompt)) pushJSON(texts, body.prompt);
  else collectContent(texts, body.prompt, false, userOnly);
  if (typeof body.input === "string") pushText(texts, body.input);
  else if (Array.isArray(body.input)) collectInputItems(texts, body.input, userOnly);
  if (Array.isArray(body.contents)) {
    for (const content of body.contents) {
      if (!isObject(content)) continue;
      // Gemini marks the model's turns as model; a tool's result comes back
      // in a functionResponse part, which collectContent leaves out.
      if (userOnly && content.role === "model") continue;
      collectContent(texts, content.parts, false, userOnly);
    }
  }
  for (const instruction of [body.systemInstruction, body.system_instruction]) {
    if (isObject(instruction)) collectContent(texts, instruction.parts, false, false);
  }
  // Tool names, descriptions and parameter schemas, in every format.
  pushJSON(texts, body.tools);
  if (format === "openai_responses") {
    for (const key of RESPONSES_JSON_KEYS) pushJSON(texts, body[key]);
  }
  // Gemini embedding requests: one content, or a batch of requests.
  if (isObject(body.content)) collectContent(texts, body.content.parts, false, userOnly);
  if (Array.isArray(body.requests)) {
    for (const request of body.requests) {
      if (isObject(request) && isObject(request.content)) collectContent(texts, request.content.parts, false, userOnly);
    }
  }
  pushText(texts, body.query);
  if (Array.isArray(body.documents)) {
    for (const document of body.documents) pushJSON(texts, document);
  }
  for (const key of TASK_TEXT_KEYS) collectContent(texts, body[key], false, userOnly);
  if (isObject(body.input)) {
    collectContent(texts, body.input.prompt, false, userOnly);
    pushText(texts, body.input.negative_prompt);
    if (Array.isArray(body.input.messages)) {
      for (const message of body.input.messages) {
        if (!isObject(message)) continue;
        if (userOnly && MACHINE_ROLES.includes(message.role)) continue;
        collectContent(texts, message.content, false, userOnly);
      }
    }
  }
  if (isObject(body.parameters)) pushText(texts, body.parameters.negative_prompt);
  if (Array.isArray(body.instances)) {
    for (const instance of body.instances) {
      if (isObject(instance)) pushText(texts, instance.prompt);
    }
  }
  if (Array.isArray(body.content)) collectContent(texts, body.content, false, userOnly);
  return texts;
}

// Go-style patterns often start with (?i); JavaScript takes it as a flag.
function compileRule(rule, id) {
  const caseSensitive = rule.caseSensitive === true;
  if (rule.type !== "regex") {
    return {
      id: id,
      keyword: caseSensitive ? rule.pattern : rule.pattern.toLowerCase(),
      caseSensitive: caseSensitive,
    };
  }
  let source = rule.pattern;
  let insensitive = !caseSensitive;
  if (source.startsWith("(?i)")) {
    source = source.slice(4);
    insensitive = true;
  }
  try {
    return { id: id, regex: new RegExp(source, insensitive ? "i" : "") };
  } catch (error) {
    throw new Error('Rule "' + id + '" has an invalid regular expression');
  }
}

// A rule without an id is named by its position in the list: rule-1, rule-2.
function compileRules(config) {
  const rules = config.rules || [];
  const compiled = [];
  for (let i = 0; i < rules.length; i++) {
    const rule = rules[i];
    if (isObject(rule) && rule.pattern) compiled.push(compileRule(rule, rule.id || "rule-" + (i + 1)));
  }
  return compiled;
}

function matches(rule, text, lowered) {
  if (rule.regex) return rule.regex.test(text);
  return (rule.caseSensitive ? text : lowered).includes(rule.keyword);
}

// The keyword list stays in Go: a hook reads ctx.config.keywords as
// {count, longest}, and utils.keywords finds the words in a text.
function hasKeywords(config) {
  return isObject(config.keywords) && config.keywords.count > 0;
}

// firstMatch returns the id of the first rule that matches one of texts,
// "keywords" when only the keyword list does, or "", with the words of the
// keyword list that matched, at most KEYWORD_REPORT_LIMIT of them.
function firstMatch(config, rules, texts) {
  if (rules.length > 0) {
    const lowered = texts.map((text) => text.toLowerCase());
    for (const rule of rules) {
      for (let i = 0; i < texts.length; i++) {
        if (matches(rule, texts[i], lowered[i])) return { ruleId: rule.id, words: [] };
      }
    }
  }
  // A keyword is one line, so joining the texts by line breaks finds no
  // keyword that none of them holds.
  if (hasKeywords(config) && texts.length > 0) {
    const found = utils.keywords("keywords", texts.join("\n"), { caseSensitive: config.keywordsCaseSensitive === true });
    if (found.length > 0) return { ruleId: "keywords", words: found };
  }
  return { ruleId: "", words: [] };
}

// A finding's category is short: the first five words that matched, each cut
// to 32 characters, joined by commas. The words are keywords of the list
// the administrator wrote, never the text around them.
const KEYWORD_REPORT_LIMIT = 5;
const KEYWORD_REPORT_CHARS = 32;

function keywordFindings(found) {
  const words = [];
  for (const word of found.slice(0, KEYWORD_REPORT_LIMIT)) {
    const text = Array.from(String(word)).slice(0, KEYWORD_REPORT_CHARS).join("");
    if (text.trim() !== "" && !words.includes(text)) words.push(text);
  }
  if (words.length === 0) return undefined;
  return [{ rule: "keywords", category: words.join(", "), count: found.length }];
}

// The text of the request's documents: text, PDF and DOCX files, as far as
// the host reads them. Images, and files the request only names by id or
// URL, are not read.
function attachmentTexts() {
  const texts = [];
  for (const attachment of utils.attachments()) {
    if (!attachment.ref || attachment.kind !== "document") continue;
    const read = utils.mediaText(attachment.ref);
    if (read && typeof read.text === "string") pushText(texts, read.text);
  }
  return texts;
}

// scopeAll checks every text of the request, as the plugin did before a
// scope existed; the default checks the messages the user wrote.
function scopeAll(config) {
  return config.scope === "all";
}

// check reads the attachments only when the text passed, and only when
// asked: at ingress.
function check(ctx, req, attachments) {
  const config = ctx.config || {};
  const rules = compileRules(config);
  if (rules.length === 0 && !hasKeywords(config)) return { action: "continue" };
  const userOnly = !scopeAll(config);
  let match = firstMatch(config, rules, collectTexts(req.body, ctx.format, userOnly));
  if (match.ruleId === "" && attachments) match = firstMatch(config, rules, attachmentTexts());
  if (match.ruleId === "") return { action: "continue" };
  // Allow and flag: the request goes upstream, and the finding records the
  // hit for administrators. The rejection message stays out of the answer.
  if (config.hitAction === "observe") {
    const findings = keywordFindings(match.words) || [{ rule: match.ruleId, count: 1 }];
    return { action: "continue", findings: findings };
  }
  const result = { action: "reject", code: "request_filtered", ruleId: match.ruleId };
  const findings = keywordFindings(match.words);
  if (findings) result.findings = findings;
  if (config.message) result.message = config.message;
  return result;
}

// Runs when an instance is saved, so a rule that cannot compile is refused
// there instead of failing every request.
export function validateConfig(config) {
  compileRules(config || {});
}

export function ingress(ctx, req) {
  return check(ctx, req, true);
}

// The final body may carry text added after ingress, such as a channel's
// parameter override. Attachments are as ingress read them.
export function egress(ctx, req) {
  return check(ctx, req, false);
}

// A regular expression can match text of any length; a stream holds back
// this much text for it.
const REGEX_HOLD = 256;

// A stream holds back enough text for the longest keyword to be found when
// it is split across two chunks.
function replyHold(config, rules) {
  let hold = hasKeywords(config) ? config.keywords.longest - 1 : 0;
  for (const rule of rules) hold = Math.max(hold, rule.regex ? REGEX_HOLD : rule.keyword.length - 1);
  return hold;
}

// With replies checked, a reply that matches a rule or the keyword list is
// stopped. hitAction applies to requests only: a reply is the model's output,
// and observe still stops it when replies is on.
export function reply(ctx, res) {
  const config = ctx.config || {};
  if (config.replies !== true) return { action: "pass" };
  const rules = compileRules(config);
  if (rules.length === 0 && !hasKeywords(config)) return { action: "pass" };
  for (const output of res.outputs) {
    if (output.text === "") continue;
    const match = firstMatch(config, rules, [output.text]);
    if (match.ruleId === "") continue;
    const findings = keywordFindings(match.words) || [{ rule: match.ruleId, count: 1 }];
    const result = { action: "stop", code: "request_filtered", findings: findings };
    if (config.message) result.message = config.message;
    return result;
  }
  return { action: "continue", hold: res.stream ? replyHold(config, rules) : 0 };
}
