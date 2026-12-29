// Mirrors allowAgent in internal/productapi/agentproxy.go.
const threadRoles = new Set(["requester", "ai_engineer", "operator", "administrator"]);

export function canUseThreads(roles?: string[]) {
  return roles?.some((role) => threadRoles.has(role)) ?? false;
}

const runRoles = new Set(["ai_engineer", "operator", "administrator", "analyst"]);

export function canStartRuns(roles?: string[]) {
  return roles?.some((role) => runRoles.has(role)) ?? false;
}

/** Mirrors Create in internal/requests. */
export function canRequest(roles?: string[]) {
  return roles?.some((role) => role === "requester" || role === "administrator") ?? false;
}
