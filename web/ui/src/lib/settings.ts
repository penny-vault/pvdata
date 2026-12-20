// A choice of a setting that is shown as checkboxes.
export interface ConfigOption {
  value: string
  name: string
  description: string
}

export type ConfigOptions = Record<string, ConfigOption[]>

export interface ConfigEntry {
  key: string
  value: string
}

export function splitChoices(value: string): string[] {
  return value.split(',').map(v => v.trim()).filter(Boolean)
}

// True when every setting with choices has at least one chosen.
export function choicesMade(entries: ConfigEntry[], options: ConfigOptions): boolean {
  return entries.every(e => !options[e.key] || splitChoices(e.value).length > 0)
}
