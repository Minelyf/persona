// Execution pools, device topology zones, and peer entity links client (docs/assistant/execution-pools.md):
// reads all effective pools (materialized plus lazily auto-migrated legacy model_profiles tiers and direct-API
// purposes), saves/materializes with optimistic revision checking, updates 3 default slots, manages pure topology
// zones, resolves pool targets (including per-machine directory translation), and reads/writes peer entity links.
import { api, enc } from "./api";
import type { CombinationLevel, CombinationVerdict, ExecutionSpec } from "./execution";

export type ExecutionPoolKind = "node" | "api";
export type ExecutionPoolMemberMode = "auto_matching" | "explicit";
export type ExecutionPoolSource = "explicit" | "legacy_tier" | "legacy_purpose";

export interface ExecutionPoolCandidate {
  spec?: ExecutionSpec;
  launcher?: string;
  speed?: string;
  permission_mode?: string;
}

export interface ExecutionPoolConfig {
  id: string;
  name?: string;
  description?: string;
  kind?: ExecutionPoolKind;
  member_mode?: ExecutionPoolMemberMode;
  machines?: string[];
  spec?: ExecutionSpec;
  launcher?: string;
  speed?: string;
  permission_mode?: string;
  candidates?: ExecutionPoolCandidate[];
  aliases?: string[];
  max_concurrent_tasks?: number;
  source?: ExecutionPoolSource;
  legacy_ref?: string;
  updated?: string;
}

export interface ExecutionPoolView extends ExecutionPoolConfig {
  materialized: boolean;
  ready_machines: string[];
  active_tasks: number;
  available_slots: number;
}

export interface ExecutionPoolRevision {
  revision: number;
  at: string;
  action: string;
  pool?: string;
  ids: string[];
}

export interface ExecutionPoolDefaultSlots {
  chat?: string;
  background?: string;
  agent?: string;
}

export interface ExecutionPoolCatalogView {
  revision: number;
  pools: ExecutionPoolView[];
  default_slots?: ExecutionPoolDefaultSlots;
  rollbacks: ExecutionPoolRevision[];
}

export interface ExecutionPoolResolveRequest {
  pool: string;
  project?: string;
  sticky_machine?: string;
  allowed_machines?: string[];
  machine_dirs?: Record<string, string>;
  spec_override?: ExecutionSpec;
}

export interface ExecutionPoolCandidateCheck {
  machine?: string;
  online?: boolean;
  candidate: number;
  launcher?: string;
  spec?: ExecutionSpec;
  level: CombinationLevel;
  headroom_known?: boolean;
  headroom_percent?: number;
  reason?: string;
}

export interface ExecutionPoolResolveResult {
  pool_id: string;
  pool_name?: string;
  kind: ExecutionPoolKind;
  matched_project?: string;
  allowed_machines?: string[];
  resolved_cwd?: string;
  machine?: string;
  sticky_hit?: boolean;
  candidate: number;
  of: number;
  spec: ExecutionSpec;
  launcher?: string;
  speed?: string;
  permission_mode?: string;
  reason: string;
  verdict: CombinationVerdict;
  active_tasks: number;
  max_concurrent_tasks?: number;
  saturated?: boolean;
  checks?: ExecutionPoolCandidateCheck[];
}

export interface TopologyZone {
  id: string;
  name?: string;
  description?: string;
  machines?: string[];
}

export interface ProjectRoute {
  id: string;
  name?: string;
  match?: string;
  zone?: string;
  machines?: string[];
  default_pool?: string;
}

export interface ExecutionTopologyView {
  revision: number;
  zones: TopologyZone[];
  project_routes: ProjectRoute[];
}

export type ResourceEntityKind = "pr" | "issue" | "doc" | "branch" | "commit" | "link" | "note";
/** Where the resource stands in its own system; the hub refuses any other value (proto.ResourceEntityStatus). */
export type ResourceEntityStatus = "open" | "draft" | "merged" | "closed" | "done";
export type EntityLinkRelation = "parent" | "produced" | "references" | "fixes" | "continues" | "relates";

export interface ResourceEntity {
  id: string;
  kind: ResourceEntityKind;
  uri?: string;
  title: string;
  status?: ResourceEntityStatus;
  summary?: string;
  updated?: string;
}

export interface EntityLink {
  id: string;
  from: string;
  to: string;
  relation: EntityLinkRelation;
  note?: string;
  created?: string;
  updated?: string;
}

export interface EntityLinkInput {
  id?: string;
  peer: string;
  direction?: "to" | "from";
  relation?: EntityLinkRelation;
  note?: string;
}

export interface EntityResourcesView {
  revision: number;
  resources: ResourceEntity[];
}

export interface EntityLinksView {
  revision: number;
  links: EntityLink[];
  resources: ResourceEntity[];
}

export const executionPools = () => api<ExecutionPoolCatalogView>("/execution/pools");

export const saveExecutionPool = (pool: ExecutionPoolConfig, revision?: number) =>
  api<{ ok: boolean; pool: ExecutionPoolConfig; revision: number }>(`/execution/pools/${enc(pool.id)}`, {
    method: "PUT",
    json: { ...pool, ...(revision !== undefined ? { revision } : {}) },
  });

export const deleteExecutionPool = (id: string, revision: number) =>
  api<{ ok: boolean; revision: number }>(`/execution/pools/${enc(id)}?revision=${encodeURIComponent(String(revision))}`, {
    method: "DELETE",
  });

export const rollbackExecutionPools = (revision?: number) =>
  api<{ ok: boolean; revision: number }>("/execution/pools/rollback", {
    method: "POST",
    json: revision !== undefined ? { revision } : {},
  });

export const resolveExecutionPool = (req: ExecutionPoolResolveRequest) =>
  api<ExecutionPoolResolveResult>("/execution/pools/resolve", {
    method: "POST",
    json: req,
  });

export const saveExecutionPoolSlots = (slots: ExecutionPoolDefaultSlots) =>
  api<{ ok: boolean; default_slots: ExecutionPoolDefaultSlots; revision: number }>("/execution/pools/slots", {
    method: "PUT",
    json: slots,
  });

export const executionTopology = () => api<ExecutionTopologyView>("/execution/topology");

export const saveExecutionTopology = (
  payload: { zones: TopologyZone[]; project_routes?: ProjectRoute[] },
  revision?: number,
) =>
  api<{ ok: boolean; revision: number; zones: TopologyZone[]; project_routes: ProjectRoute[] }>("/execution/topology", {
    method: "PUT",
    json: { ...payload, ...(revision !== undefined ? { revision } : {}) },
  });

export const entityResources = (params?: { kind?: string; uri?: string; q?: string }) => {
  const sp = new URLSearchParams();
  if (params?.kind) sp.set("kind", params.kind);
  if (params?.uri) sp.set("uri", params.uri);
  if (params?.q) sp.set("q", params.q);
  const qs = sp.toString();
  return api<EntityResourcesView>(`/entities/resources${qs ? `?${qs}` : ""}`);
};

export const saveEntityResource = (r: ResourceEntity) =>
  api<{ ok: boolean; resource: ResourceEntity; revision: number }>(`/entities/resources/${enc(r.id)}`, {
    method: "PUT",
    json: r,
  });

export const deleteEntityResource = (id: string) =>
  api<{ ok: boolean; revision: number }>(`/entities/resources/${enc(id)}`, { method: "DELETE" });

export const entityLinks = (params?: { node?: string; from?: string; to?: string; relation?: string }) => {
  const sp = new URLSearchParams();
  if (params?.node) sp.set("node", params.node);
  if (params?.from) sp.set("from", params.from);
  if (params?.to) sp.set("to", params.to);
  if (params?.relation) sp.set("relation", params.relation);
  const qs = sp.toString();
  return api<EntityLinksView>(`/entities/links${qs ? `?${qs}` : ""}`);
};

export const saveEntityLink = (l: EntityLink) =>
  api<{ ok: boolean; link: EntityLink; revision: number }>(`/entities/links/${enc(l.id)}`, {
    method: "PUT",
    json: l,
  });

export const deleteEntityLink = (id: string) =>
  api<{ ok: boolean; revision: number }>(`/entities/links/${enc(id)}`, { method: "DELETE" });
