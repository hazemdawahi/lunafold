/** Whether a value from outside has fields to read: an object, and no list. */
export const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
