import type { SettingsChange } from '#lib/addons/model.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * What a settings form tells about a field it changed (1.13.0): the label of
 * the field and what was stored before, for "Modified: 60 before" under the
 * field and for the names in the save bar. A secret (the Entra ID client
 * secret, the directory password, the SSO secret) never has a `before`: the
 * form says "Modified" alone, and no value of it goes anywhere.
 */
export type ChangedField = NonNullable<SettingsChange['changed']>[number];

/** The longest "before" shown; a longer one is cut (a list of servers, a path). */
export const BEFORE_MAX = 60;

/** What was stored, as a few words: "empty" for nothing, cut when long. */
export function beforeText(value: string | null | undefined): string {
	const text = (value ?? '').trim().replace(/\s+/g, ' ');
	if (text === '') return m.addon_form_before_empty();
	return text.length > BEFORE_MAX ? `${text.slice(0, BEFORE_MAX - 1)}…` : text;
}

/** A field that changed, with what it held before. */
export const plainField = (label: string, before: string | null | undefined): ChangedField => ({
	label,
	before: beforeText(before)
});

/** A secret that changed: its label only, never its value, never a `before`. */
export const secretField = (label: string): ChangedField => ({ label, before: null });

/** A field whose "before" is not worth showing (a certificate): "Modified" alone. */
export const bareField = secretField;

/** "Modified: 60 before. Applied when you save." or, with no `before`, "Modified. Applied when you save.". */
export function changedText(field: ChangedField): string {
	return field.before === null
		? m.addon_form_changed_secret()
		: m.addon_form_changed_before({ before: field.before });
}

/**
 * The names of the settings changed, for the save bar: only labels, each once,
 * never a value. `null` entries (a form with nothing changed) are skipped.
 */
export function detailOf(changes: readonly (SettingsChange | null | undefined)[]): string {
	const labels: string[] = [];
	for (const change of changes) {
		for (const field of change?.changed ?? []) {
			if (field.label !== '' && !labels.includes(field.label)) labels.push(field.label);
		}
	}
	return labels.join(', ');
}

/** The class that borders a changed field in the accent colour. */
export const CHANGED_BORDER = 'border-primary';
