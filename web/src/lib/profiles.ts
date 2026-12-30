import type { AddonProfile } from "../api";

export function profileError(profiles: AddonProfile[], index: number): string | undefined {
  const { id, name, indexer_ids } = profiles[index];
  if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(id)) {
    return "Use 1–64 lowercase letters, digits, hyphens or underscores. Start with a letter or digit.";
  }
  if (["play", "stream", "manifest"].includes(id)) return "This profile ID is reserved.";
  if (profiles.some((p, i) => i !== index && p.id === id)) return "Profile IDs must be unique.";
  if (!name.trim()) return "Enter a display name.";
  if (!indexer_ids.length) return "Select at least one indexer for this profile.";
}

export function toggleIndexer(ids: number[], id: number, checked: boolean): number[] {
  const next = new Set(ids);
  if (checked) next.add(id);
  else next.delete(id);
  return [...next].sort((a, b) => a - b);
}

export function installLink(manifestURL: string) {
  return manifestURL.replace(/^https?:\/\//, "stremio://");
}
