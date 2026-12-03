// JSON Schema (draft 2020-12 subset) for the protocol's schemas, for surfaces that describe their
// inputs to others: the MCP tool list (cloud mcp.ts). Same limits as the validators; the validators
// still decide (a schema here is a description, never the check).
import type { Meta, Schema } from "./schema.ts";

export type JsonSchema = { [k: string]: unknown };

const FORMATS: Record<string, string> = { "date-time": "date-time", url: "uri", email: "email" };

export function toJsonSchema(meta: Meta, description?: string): JsonSchema {
  const out = convert(meta);
  if (description) out.description = description;
  return out;
}

function convert(m: Meta): JsonSchema {
  switch (m.type) {
    case "string": {
      const s: JsonSchema = { type: "string", maxLength: m.max };
      if (m.min > 0) s.minLength = m.min;
      const f = m.format ? FORMATS[m.format] : undefined;
      if (f) s.format = f;
      return s;
    }
    case "integer":
      return { type: "integer", minimum: m.min, maximum: m.max };
    case "boolean":
      return { type: "boolean" };
    case "literal":
      return { const: m.value };
    case "enum":
      return { type: "string", enum: [...m.values] };
    case "array": {
      const s: JsonSchema = { type: "array", items: convert(m.item), maxItems: m.max };
      if (m.min > 0) s.minItems = m.min;
      return s;
    }
    case "object": {
      const properties: Record<string, JsonSchema> = {};
      for (const [k, v] of Object.entries(m.shape)) properties[k] = convert(v);
      const required = Object.keys(m.shape).filter((k) => !m.optional.includes(k));
      return { type: "object", properties, ...(required.length ? { required } : {}), additionalProperties: false };
    }
    case "record":
      return { type: "object", additionalProperties: convert(m.value), maxProperties: m.max };
    case "nullable":
      return { anyOf: [convert(m.inner), { type: "null" }] };
    case "union":
      return { oneOf: Object.values(m.variants).map(convert) };
    case "json":
      return {};
  }
}

/** An object schema's input description, each property with its doc line. `omit`: properties left out (an action's retiredParams). */
export function inputSchema(params: Schema<unknown>, docs: Record<string, string> = {}, omit: readonly string[] = []): JsonSchema {
  const s = convert(params.meta);
  const props = s.properties as Record<string, JsonSchema> | undefined;
  if (props) for (const [k, d] of Object.entries(docs)) if (props[k] && d) props[k] = { ...props[k], description: d };
  if (props) for (const k of omit) delete props[k];
  if (omit.length && Array.isArray(s.required)) s.required = (s.required as string[]).filter((k) => !omit.includes(k));
  return s;
}
