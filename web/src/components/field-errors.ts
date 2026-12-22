import { ApiError } from "@/app/api";

// The refusals a form shows at its fields.

/** A refusal's messages by field, for the fields the page shows. */
export type FieldErrors = Readonly<Record<string, readonly string[]>>;

/** The messages `err` has for its fields; empty for a failure that names none. */
export function fieldErrors(err: unknown): FieldErrors {
  const out: Record<string, string[]> = {};
  if (err instanceof ApiError) {
    for (const f of err.fields.filter((f) => f.field !== "")) {
      out[f.field] = [...(out[f.field] ?? []), f.message];
    }
  }
  return out;
}

/** `errs` without those of `fields`, the ones just changed. */
export function withoutFields(errs: FieldErrors, fields: readonly string[]): FieldErrors {
  return Object.fromEntries(Object.entries(errs).filter(([k]) => !fields.includes(k)));
}
