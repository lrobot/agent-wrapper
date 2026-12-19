import type {
  HealthResponse,
  InstancesResponse,
  ProxyMode,
  RunRequest,
  TestResult,
  Wire,
} from "./types";

function authHeaders(token?: string): Record<string, string> {
  const headers: Record<string, string> = {};
  if (token && token.trim()) {
    headers["X-Agent-Server-Token"] = token.trim();
  }
  return headers;
}

export function proxyPathFor(instance: string, wire: Wire): string {
  switch (wire) {
    case "chat":
      return `/proxy/${encodeURIComponent(instance)}/chat/chat/completions`;
    case "responses":
      return `/proxy/${encodeURIComponent(instance)}/responses/responses`;
    case "anthropic":
      return `/proxy/${encodeURIComponent(instance)}/anthropic/v1/messages`;
  }
}

export async function fetchHealth(token?: string): Promise<HealthResponse> {
  const res = await fetch("/api/health", { headers: authHeaders(token) });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function fetchInstances(token?: string): Promise<InstancesResponse> {
  const res = await fetch("/api/instances", { headers: authHeaders(token) });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `HTTP ${res.status}`);
  }
  return data;
}

export async function reloadConfig(token?: string): Promise<{ instance_count: number }> {
  const res = await fetch("/api/reload", {
    method: "POST",
    headers: authHeaders(token),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `HTTP ${res.status}`);
  }
  return data;
}

export async function fetchModels(
  instance: string,
  proxyMode: ProxyMode,
  token?: string,
): Promise<{ models: string[]; ttfb_ms: number; proxy_mode: string }> {
  const qs = new URLSearchParams({ proxy: proxyMode });
  const res = await fetch(
    `/api/instances/${encodeURIComponent(instance)}/models?${qs.toString()}`,
    { headers: authHeaders(token) },
  );
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `HTTP ${res.status}`);
  }
  return {
    models: Array.isArray(data.models) ? data.models : [],
    ttfb_ms: typeof data.ttfb_ms === "number" ? data.ttfb_ms : 0,
    proxy_mode: typeof data.proxy_mode === "string" ? data.proxy_mode : "direct",
  };
}

export function buildPayload(req: RunRequest): Record<string, unknown> {
  if (req.rawBody && req.rawBody.trim()) {
    return JSON.parse(req.rawBody);
  }
  const maxTokens = Math.max(1, req.maxTokens || 64);
  if (req.wire === "chat") {
    const messages: Array<{ role: string; content: string }> = [];
    if (req.systemPrompt?.trim()) {
      messages.push({ role: "system", content: req.systemPrompt.trim() });
    }
    messages.push({ role: "user", content: req.prompt });
    const body: Record<string, unknown> = {
      model: req.model,
      messages,
      stream: req.stream,
      max_tokens: maxTokens,
    };
    if (req.stream) {
      body.stream_options = { include_usage: true };
    }
    if (typeof req.temperature === "number" && !Number.isNaN(req.temperature)) {
      body.temperature = req.temperature;
    }
    return body;
  }
  if (req.wire === "responses") {
    const body: Record<string, unknown> = {
      model: req.model,
      input: req.prompt,
      stream: req.stream,
      max_output_tokens: maxTokens,
    };
    if (req.systemPrompt?.trim()) {
      body.instructions = req.systemPrompt.trim();
    }
    if (typeof req.temperature === "number" && !Number.isNaN(req.temperature)) {
      body.temperature = req.temperature;
    }
    return body;
  }
  const body: Record<string, unknown> = {
    model: req.model,
    messages: [{ role: "user", content: req.prompt }],
    stream: req.stream,
    max_tokens: maxTokens,
  };
  if (req.systemPrompt?.trim()) {
    body.system = req.systemPrompt.trim();
  }
  if (typeof req.temperature === "number" && !Number.isNaN(req.temperature)) {
    body.temperature = req.temperature;
  }
  return body;
}

interface ParsedChunk {
  text?: string;
  inputTokens?: number;
  outputTokens?: number;
}

function parseJsonEvent(wire: Wire, obj: any): ParsedChunk {
  if (!obj || typeof obj !== "object") return {};
  const out: ParsedChunk = {};

  if (wire === "chat") {
    const delta = obj.choices?.[0]?.delta?.content;
    const msg = obj.choices?.[0]?.message?.content;
    if (typeof delta === "string" && delta.length > 0) out.text = delta;
    else if (typeof msg === "string" && msg.length > 0) out.text = msg;
    if (typeof obj.usage?.prompt_tokens === "number") out.inputTokens = obj.usage.prompt_tokens;
    if (typeof obj.usage?.completion_tokens === "number") out.outputTokens = obj.usage.completion_tokens;
    return out;
  }

  if (wire === "responses") {
    if (obj.type === "response.output_text.delta" && typeof obj.delta === "string") {
      out.text = obj.delta;
    } else if (typeof obj.output_text === "string" && obj.output_text.length > 0) {
      out.text = obj.output_text;
    } else if (Array.isArray(obj.output)) {
      const texts: string[] = [];
      for (const item of obj.output) {
        if (Array.isArray(item?.content)) {
          for (const part of item.content) {
            if (typeof part?.text === "string") texts.push(part.text);
          }
        }
      }
      if (texts.length > 0) out.text = texts.join("");
    }
    const usage = obj.usage ?? obj.response?.usage;
    if (typeof usage?.input_tokens === "number") out.inputTokens = usage.input_tokens;
    if (typeof usage?.output_tokens === "number") out.outputTokens = usage.output_tokens;
    return out;
  }

  // anthropic
  if (obj.type === "content_block_delta" && obj.delta?.type === "text_delta" && typeof obj.delta?.text === "string") {
    out.text = obj.delta.text;
  } else if (Array.isArray(obj.content)) {
    const texts = obj.content
      .filter((p: any) => p?.type === "text" && typeof p?.text === "string")
      .map((p: any) => p.text);
    if (texts.length > 0) out.text = texts.join("");
  }
  if (typeof obj.message?.usage?.input_tokens === "number") out.inputTokens = obj.message.usage.input_tokens;
  if (typeof obj.usage?.input_tokens === "number") out.inputTokens = obj.usage.input_tokens;
  if (typeof obj.usage?.output_tokens === "number") out.outputTokens = obj.usage.output_tokens;
  return out;
}

export async function runProbe(req: RunRequest): Promise<TestResult> {
  const id = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
  const timestamp = new Date().toISOString();
  const baseResult: TestResult = {
    id,
    timestamp,
    instance: req.instance,
    wire: req.wire,
    model: req.model,
    stream: req.stream,
    proxyModeRequested: req.proxyMode,
    proxyModeUsed: "unknown",
    status: 0,
    ok: false,
    upstreamTtfbMs: null,
    clientTtfbMs: null,
    ttftMs: null,
    totalMs: 0,
    outputTokens: null,
    inputTokens: null,
    tps: null,
    outputText: "",
    rawOutput: "",
  };

  let payload: Record<string, unknown>;
  try {
    payload = buildPayload(req);
  } catch (err) {
    return {
      ...baseResult,
      error: `invalid JSON payload: ${(err as Error).message}`,
    };
  }

  const controller = new AbortController();
  const abortFromParent = () => controller.abort();
  req.signal?.addEventListener("abort", abortFromParent, { once: true });
  const timeoutId = req.timeoutMs
    ? window.setTimeout(() => controller.abort(), req.timeoutMs)
    : undefined;

  const start = performance.now();
  try {
    const res = await fetch(proxyPathFor(req.instance, req.wire), {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Agent-Proxy-Mode": req.proxyMode,
        ...authHeaders(req.token),
      },
      body: JSON.stringify(payload),
      signal: controller.signal,
    });

    baseResult.clientTtfbMs = Math.round(performance.now() - start);
    baseResult.status = res.status;
    baseResult.ok = res.ok;
    const upTtfb = res.headers.get("X-Agent-Server-Upstream-TTFB-Ms");
    if (upTtfb !== null && upTtfb !== "") {
      const parsed = Number(upTtfb);
      if (Number.isFinite(parsed)) baseResult.upstreamTtfbMs = parsed;
    }
    baseResult.proxyModeUsed = res.headers.get("X-Agent-Server-Proxy-Mode") || "direct";

    const contentType = (res.headers.get("content-type") || "").toLowerCase();
    const isSSE = contentType.includes("text/event-stream");

    if (!res.ok) {
      const text = await res.text();
      baseResult.totalMs = Math.round(performance.now() - start);
      baseResult.rawOutput = text;
      baseResult.error = `HTTP ${res.status}: ${text.slice(0, 300)}`;
      return baseResult;
    }

    if (isSSE && res.body) {
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = "";
      let fullText = "";
      let rawText = "";

      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        const chunk = decoder.decode(value, { stream: true });
        rawText += chunk;
        req.onRaw?.(rawText);

        buffer += chunk;
        const lines = buffer.split(/\r?\n/);
        buffer = lines.pop() ?? "";

        for (const line of lines) {
          if (!line.startsWith("data:")) continue;
          const dataStr = line.slice(5).trim();
          if (!dataStr || dataStr === "[DONE]") continue;
          let obj: any;
          try {
            obj = JSON.parse(dataStr);
          } catch {
            continue;
          }
          const parsed = parseJsonEvent(req.wire, obj);
          if (parsed.text) {
            if (baseResult.ttftMs === null) {
              baseResult.ttftMs = Math.round(performance.now() - start);
            }
            fullText += parsed.text;
            req.onText?.(fullText);
          }
          if (parsed.inputTokens !== undefined) baseResult.inputTokens = parsed.inputTokens;
          if (parsed.outputTokens !== undefined) baseResult.outputTokens = parsed.outputTokens;
        }
      }

      baseResult.outputText = fullText;
      baseResult.rawOutput = rawText;
    } else {
      const rawText = await res.text();
      baseResult.rawOutput = rawText;
      req.onRaw?.(rawText);
      try {
        const obj = JSON.parse(rawText);
        const parsed = parseJsonEvent(req.wire, obj);
        if (parsed.text) {
          baseResult.outputText = parsed.text;
          baseResult.ttftMs = Math.round(performance.now() - start);
          req.onText?.(parsed.text);
        }
        if (parsed.inputTokens !== undefined) baseResult.inputTokens = parsed.inputTokens;
        if (parsed.outputTokens !== undefined) baseResult.outputTokens = parsed.outputTokens;
      } catch {
        baseResult.outputText = rawText;
        req.onText?.(rawText);
      }
    }

    baseResult.totalMs = Math.round(performance.now() - start);
    if (baseResult.outputTokens && baseResult.outputTokens > 0 && baseResult.totalMs > 0) {
      const genMs = baseResult.ttftMs !== null && baseResult.totalMs > baseResult.ttftMs
        ? baseResult.totalMs - baseResult.ttftMs
        : baseResult.totalMs;
      baseResult.tps = Math.round((baseResult.outputTokens / (genMs / 1000)) * 10) / 10;
    }
    return baseResult;
  } catch (err) {
    baseResult.totalMs = Math.round(performance.now() - start);
    baseResult.error = (err as Error).name === "AbortError"
      ? "aborted or timed out"
      : (err as Error).message;
    return baseResult;
  } finally {
    if (timeoutId !== undefined) window.clearTimeout(timeoutId);
    req.signal?.removeEventListener("abort", abortFromParent);
  }
}

export function exportHistoryJSON(items: TestResult[]): void {
  const blob = new Blob([JSON.stringify({ exported_at: new Date().toISOString(), results: items }, null, 2)], {
    type: "application/json",
  });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `agent-server-benchmark-${Date.now()}.json`;
  a.click();
  URL.revokeObjectURL(url);
}
