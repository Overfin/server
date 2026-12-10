// Words and numbers as the panel writes them.
export { ago, day, when } from '@overfin/ui';

/** plural: "1 stream", "3 streams". */
export const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** toLocalInput turns an RFC 3339 time into a datetime-local value. */
export function toLocalInput(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** numberIn reads a number field: the panel's are all whole numbers.
 * Empty, not a number, or with decimals, it refuses with a message naming
 * the field, so nothing is saved as 0 or "no limit" by mistake, and the
 * server isn't sent what it can't read; zero, when given, says what 0
 * means there. */
export function numberIn(value: unknown, label: string, zero?: string): number {
  const v = String(value ?? '').trim();
  if (v === '' || !Number.isFinite(Number(v))) throw new Error(`${label}: enter a number${zero ? ` (${zero})` : ''}.`);
  if (!Number.isInteger(Number(v))) throw new Error(`${label}: enter a whole number, without decimals.`);
  return Number(v);
}

/** limitsIn reads a paired server's limits as numberIn reads one field:
 * an emptied field is refused, not sent as 0 (no cap, or none at all). */
export function limitsIn(l: object): Record<string, number> {
  const labels: Record<string, string> = {
    streams: 'Streams at once', transcodes: 'Transcodes among them', bitrateKbps: 'Bitrate cap (kbps)',
    downloads: 'Downloads at once', downloadsPerDay: 'Downloads a day', downloadKbps: 'Download speed cap (kbps)',
    scansPerDay: 'Scans a day',
  };
  return Object.fromEntries(Object.entries(labels).map(([k, label]) => [k, numberIn((l as Record<string, unknown>)[k], label)]));
}

/** clock is a position: "4:05", "1:02:07". */
export function clock(ms: number): string {
  const s = Math.floor(ms / 1000), h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60;
  return `${h ? `${h}:${String(m).padStart(2, '0')}` : m}:${String(s % 60).padStart(2, '0')}`;
}

/** message is an error's text. */
export const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// Languages' names, Overfin's (as the site and the player name them),
// given with the session.
const languageNames = new Map<string, string>();
export function setLanguageNames(list: { tag: string; name: string }[]) {
  for (const l of list) languageNames.set(l.tag, l.name);
}

/**
 * languageName is a language tag in words, the language named in itself:
 * "fr-CA" is "Français (Canada)"; a variant Overfin doesn't name, its
 * language's name; one it doesn't know, the tag.
 */
export function languageName(tag: string): string {
  return languageNames.get(tag) ?? languageNames.get(tag.split(/[-_]/)[0].toLowerCase()) ?? tag;
}

// Countries' names in English, as the panel is written: "Canada (CA)".
let regions: Intl.DisplayNames | null = null;
try { regions = new Intl.DisplayNames(['en'], { type: 'region' }); } catch { regions = null; }

/** countryName names a country by its ISO 3166 code: "Canada (CA)". */
export const countryName = (cc: string) => `${(regions && regions.of(cc)) || cc} (${cc})`;
