import { describe, expect, it } from "vitest";
import { installLink, profileError, toggleIndexer } from "./profiles";

const es = { id: "es", name: "Seedstrem ES", indexer_ids: [1, 2] };

describe("manifest profiles", () => {
  it.each(["", "ES", "-es", "../es", "es/fr", "es%2Ffr", "manifest.json", "stream", "play", "manifest", "a".repeat(65)])(
    "rejects unsafe or reserved ID %j",
    (id) => expect(profileError([{ ...es, id }], 0)).toBeTruthy(),
  );

  it("allows overlapping trackers but requires unique IDs and a display name", () => {
    expect(profileError([es, { ...es, id: "fr-2" }], 1)).toBeUndefined();
    expect(profileError([es, { ...es, name: "FR" }], 1)).toMatch(/unique/);
    expect(profileError([{ ...es, name: "  " }], 0)).toMatch(/display name/);
  });

  it("keeps selections independent and rejects removing the last tracker", () => {
    const ids = toggleIndexer(es.indexer_ids, 1, false);
    expect(toggleIndexer(ids, 2, true)).toEqual([2]);
    expect(toggleIndexer(ids, 1, true)).toEqual([1, 2]);
    const empty = toggleIndexer(ids, 2, false);
    expect(profileError([{ ...es, indexer_ids: empty }], 0)).toMatch(/at least one/);
    expect(es.indexer_ids).toEqual([1, 2]);
  });

  it("preserves the external URL's port and path for both installation types", () => {
    expect(installLink("https://test:8443/path/stremio/es/manifest.json"))
      .toBe("stremio://test:8443/path/stremio/es/manifest.json");
    expect(installLink("http://test/stremio/manifest.json")).toBe("stremio://test/stremio/manifest.json");
  });
});
