// Shapes of studio's API answers (internal/api).
export interface App {
  id: string;
  cluster: string;
  namespace: string;
  name: string;
  cloneUrl: string;
  webUrl: string;
  template: string;
  templateVersion: string;
  createdBy: string;
  createdAt: string;
  functions: string[];
  /** Where the published app is served. */
  appUrl: string;
}

export interface Session {
  id: string;
  appId: string;
  owner: string;
  status: string;
  workspaceUrl: string;
  draftHead: string;
  createdAt: string;
  lastSeen: string;
}

export type PublishPhase = "building" | "deploying" | "live" | "failed" | "superseded";

export interface Publish {
  id: string;
  appId: string;
  kind: "publish" | "sync";
  commitSha: string;
  phase: PublishPhase;
  message: string;
  startedBy: string;
  startedAt: string;
  updatedAt: string;
}

export interface PrereqItem {
  id: string;
  status: "ok" | "missing" | "info";
  message: string;
  fixable: boolean;
}

export interface Items<T> {
  items: T[];
}

export function nsPath(cluster: string, namespace: string): string {
  return `/api/v1/clusters/${encodeURIComponent(cluster)}/namespaces/${encodeURIComponent(namespace)}`;
}

export function appPath(cluster: string, namespace: string, app: string): string {
  return `${nsPath(cluster, namespace)}/apps/${encodeURIComponent(app)}`;
}
