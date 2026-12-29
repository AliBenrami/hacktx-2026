"use client";

// Tools and models an agent can be given, read from the agent service so the
// builder never offers something a run cannot use.

import { useEffect, useState } from "react";
import type { IconName } from "@/components/ui/Icon";
import { agentRequest } from "@/lib/api";

export type PackTool = { id: string; name: string; description: string; side_effect: string };
export type Pack = {
  id: string;
  name: string;
  description: string;
  connected: boolean;
  account?: string;
  method?: string;
  token_accepted: boolean;
  token_hint?: string;
  oauth_available: boolean;
  /** Works for everyone; there is nothing to connect. */
  no_account?: boolean;
  tools: PackTool[];
};
export type ModelOption = { id: string; name: string; tools: boolean };
export type Catalog = { packs: Pack[]; models: ModelOption[]; defaultModel: string; loaded: boolean; error: string };

/** The scripted model the agent service ships for trying the console without a key. */
export const DEMO_MODEL = "demo/scripted";

export const loadPacks = async () => (await agentRequest<{ packs: Pack[] }>("/tool-packs")).packs;

export const writes = (t: PackTool) => t.side_effect === "WRITE";
export const usable = (p: Pack) => p.connected || !!p.no_account;
export const toolLabel = (t: { name: string }) => {
  const words = t.name.replace(/_/g, " ");
  return words[0].toUpperCase() + words.slice(1);
};

const icons: Record<string, IconName> = { web: "globe", tavily: "search", gdrive: "file", notion: "scroll-text", slack: "message", linear: "activity", sentry: "gauge" };
export const packIcon = (id: string): IconName => icons[id] ?? "code";

/**
 * Packs a person can give an agent. `repo` is left out: its tools need the
 * repository scope that only GitHub rules and automations provide.
 */
export function useCatalog(): Catalog {
  const [state, setState] = useState<Catalog>({ packs: [], models: [], defaultModel: "", loaded: false, error: "" });
  useEffect(() => {
    let stop = false;
    void Promise.allSettled([loadPacks(), agentRequest<{ models: ModelOption[]; default: string }>("/models")]).then(([packs, models]) => {
      if (stop) return;
      setState({
        packs: packs.status === "fulfilled" ? packs.value.filter((p) => p.id !== "repo") : [],
        models: models.status === "fulfilled" ? models.value.models : [],
        defaultModel: models.status === "fulfilled" ? models.value.default : "",
        loaded: true,
        error: packs.status === "rejected" ? "The tool list could not be loaded." : models.status === "rejected" ? "The model list could not be loaded." : "",
      });
    });
    return () => { stop = true; };
  }, []);
  return state;
}
