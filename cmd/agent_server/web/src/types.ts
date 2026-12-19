export type Wire = "chat" | "responses" | "anthropic";
export type ProxyMode = "auto" | "direct" | "global";

export interface HealthResponse {
  status: string;
  version: string;
  auth_required: boolean;
  instance_count?: number;
  has_global_proxy?: boolean;
  reload_enabled?: boolean;
}

export interface InstanceView {
  name: string;
  type: string;
  wires: Wire[];
  primary_wire?: Wire;
  auth_modes: Record<string, string>;
  models?: string[];
  has_secret: boolean;
  secret_error?: string;
  has_proxy: boolean;
}

export interface BrokenInstanceView {
  name: string;
  reason: string;
}

export interface InstancesResponse {
  count: number;
  instances: InstanceView[];
  broken?: BrokenInstanceView[];
  load_error?: string;
}

export interface RunRequest {
  instance: string;
  wire: Wire;
  model: string;
  prompt: string;
  systemPrompt?: string;
  stream: boolean;
  maxTokens: number;
  temperature?: number;
  rawBody?: string;
  proxyMode: ProxyMode;
  timeoutMs?: number;
  token?: string;
  signal?: AbortSignal;
  onText?: (text: string) => void;
  onRaw?: (chunk: string) => void;
}

export interface TestResult {
  id: string;
  timestamp: string;
  instance: string;
  wire: Wire;
  model: string;
  stream: boolean;
  proxyModeRequested: ProxyMode;
  proxyModeUsed: string;
  status: number;
  ok: boolean;
  upstreamTtfbMs: number | null;
  clientTtfbMs: number | null;
  ttftMs: number | null;
  totalMs: number;
  outputTokens: number | null;
  inputTokens: number | null;
  tps: number | null;
  outputText: string;
  rawOutput: string;
  error?: string;
}
