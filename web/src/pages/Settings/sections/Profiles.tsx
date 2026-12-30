import { Icon } from "../../../components/Icon";
import { profileError } from "../../../lib/profiles";
import { SectionCard, TextField } from "../fields";
import { IndexerList, IndexerPicker } from "../Indexers";
import { SectionProps } from "../types";

export function Profiles({ config, update }: SectionProps) {
  const profiles = config.addon.profiles;
  return (
    <SectionCard
      title="Manifest profiles"
      description="Choose indexers for each Stremio add-on, then install it from the Dashboard. The default add-on and RSS keep using the global selection."
    >
      <IndexerList prowlarr={config.prowlarr}>
        {(indexers) => profiles.map((profile, i) => {
          const error = profileError(profiles, i);
          return (
            <fieldset
              key={i}
              aria-labelledby={`profile-${i}`}
              className="flex min-w-0 flex-col gap-3 border-t border-base-content/10 pt-4 [&_input]:scroll-mb-28"
            >
              <div className="flex items-center justify-between gap-2">
                <h3 id={`profile-${i}`} className="font-semibold">Profile {i + 1}</h3>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm text-error"
                  onClick={() => update((c) => c.addon.profiles.splice(i, 1))}
                >
                  <Icon name="trash" size={16} />
                  Delete
                </button>
              </div>
              <div className="grid gap-3 lg:grid-cols-2">
                <TextField
                  label="Profile ID"
                  placeholder="es"
                  value={profile.id}
                  onChange={(v) => update((c) => (c.addon.profiles[i].id = v))}
                />
                <TextField
                  label="Display name"
                  placeholder="Seedstrem ES"
                  value={profile.name}
                  onChange={(v) => update((c) => (c.addon.profiles[i].name = v))}
                />
              </div>
              <div className="text-sm opacity-70">
                <code className="wrap-anywhere">/stremio/{profile.id || "…"}/manifest.json</code>
                <p>Changing the ID requires reinstalling this add-on.</p>
              </div>
              <IndexerPicker
                indexers={indexers}
                selected={profile.indexer_ids}
                onChange={(ids) => update((c) => (c.addon.profiles[i].indexer_ids = ids))}
              />
              {error && <p role="alert" className="text-sm text-error">{error}</p>}
            </fieldset>
          );
        })}
      </IndexerList>
      <button
        type="button"
        className="btn btn-outline btn-sm self-start"
        onClick={() =>
          update((c) => c.addon.profiles.push({ id: "", name: "", indexer_ids: [] }))
        }
      >
        <Icon name="plus" size={16} />
        Add profile
      </button>
    </SectionCard>
  );
}
