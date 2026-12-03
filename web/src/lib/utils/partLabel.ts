// The one rule for naming a part in the UI. Mirrors objectref.PartLabel on the
// backend (internal/objectref/label.go): MPN, then short description, then
// description. Generic parts usually have no MPN and are named by description;
// a part with none of the three reads as UNNAMED_PART rather than a blank.

export const UNNAMED_PART = 'Unnamed part';

export interface PartNameFields {
  mpn?: string | null;
  short_description?: string | null;
  description?: string | null;
}

/** First non-blank of MPN, short description, description; else UNNAMED_PART. */
export function partLabel(p: PartNameFields | null | undefined, fallback: string = UNNAMED_PART): string {
  for (const v of [p?.mpn, p?.short_description, p?.description]) {
    const s = v?.trim();
    if (s) return s;
  }
  return fallback;
}

/** True when the part is named by its MPN (a code, rendered monospace). */
export function hasMpn(p: PartNameFields | null | undefined): boolean {
  return !!p?.mpn?.trim();
}
