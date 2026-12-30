import { ReactNode, useState } from "react";
import { api, Config, ProwlarrIndexer } from "../../api";
import { toggleIndexer } from "../../lib/profiles";

// Load once for all pickers on the page, using the current connection draft.
export function IndexerList({
  prowlarr,
  children,
}: {
  prowlarr: Config["prowlarr"];
  children: (indexers: ProwlarrIndexer[] | null) => ReactNode;
}) {
  const [indexers, setIndexers] = useState<ProwlarrIndexer[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  async function load() {
    setLoading(true);
    setError("");
    try {
      const res = await api.listProwlarrIndexers(prowlarr.url, prowlarr.api_key);
      if (!res.ok || !res.indexers) throw new Error(res.error || "Couldn't load indexers");
      setIndexers(res.indexers);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setLoading(false);
    }
  }

  return (
    <>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <button type="button" className="btn btn-outline btn-sm" disabled={loading} onClick={load}>
          {loading ? "Loading…" : error ? "Retry" : indexers ? "Reload indexers" : "Load indexers"}
        </button>
        {error ? (
          <span role="alert" className="wrap-anywhere text-error">{error}</span>
        ) : indexers?.length === 0 && (
          <span role="status">No enabled torrent indexers found.</span>
        )}
      </div>
      {children(indexers)}
    </>
  );
}

export function IndexerPicker({
  indexers,
  selected,
  onChange,
}: {
  indexers: ProwlarrIndexer[] | null;
  selected: number[];
  onChange: (ids: number[]) => void;
}) {
  if (!indexers) {
    return selected.length > 0 && (
      <p className="wrap-anywhere text-sm opacity-70">Selected indexers {selected.map((id) => `#${id}`).join(", ")}</p>
    );
  }
  // Missing selections stay visible and removable. Never silently drop them.
  const missing = selected
    .filter((id) => !indexers.some((ix) => ix.id === id))
    .map((id) => ({ id, name: "Unavailable" }));

  return (
    <div className="grid gap-2 [grid-template-columns:repeat(auto-fit,minmax(min(100%,11rem),1fr))]">
      {[...indexers, ...missing].map(({ id, name }) => (
        <label key={id} className="flex min-h-7 min-w-0 cursor-pointer items-center gap-2 text-sm">
          <input
            type="checkbox"
            className="checkbox checkbox-sm shrink-0"
            checked={selected.includes(id)}
            onChange={(e) => onChange(toggleIndexer(selected, id, e.target.checked))}
          />
          <span className="wrap-anywhere">{name} <span className="opacity-60">#{id}</span></span>
        </label>
      ))}
    </div>
  );
}
