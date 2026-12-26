import type { AddonId, AdminAddon } from '#lib/api/types.ts';
import { textOf } from './text.ts';

/*
 * The catalogue of Administration > Components: the category of each
 * component and the search over its name, its description and its keywords.
 * All of it lives in the web app: the server sends the whole list and
 * filters nothing. The keywords are messages (`addon_<id>_keywords`, a list
 * separated by commas), so they are translated. A component this version of
 * the web app does not know has no category (it shows under "All" only) and
 * no keyword.
 */

export type Category = 'personal' | 'files' | 'accounts' | 'tools';

/** The categories, in the order of the chips. */
export const CATEGORIES: readonly Category[] = ['personal', 'files', 'accounts', 'tools'];

/** The category of each component compiled into this version. */
export const CATEGORY: Readonly<Record<AddonId, Category>> = {
	notes: 'personal',
	calendar: 'personal',
	reminders: 'personal',
	caldav: 'personal',
	history: 'files',
	devices: 'files',
	webdav: 'files',
	sso: 'accounts',
	entra: 'accounts',
	ldap: 'accounts',
	ntfsimport: 'accounts',
	videopreviews: 'tools',
	convert: 'tools'
};

/** The category of a component, null for one this version does not know. */
export function categoryOf(id: AddonId): Category | null {
	return Object.hasOwn(CATEGORY, id) ? CATEGORY[id] : null;
}

/** The message key of a category's name. */
export function categoryKey(category: Category): string {
	return `addons_category_${category}`;
}

/** Lower case, without accents: "Événements" and "evenements" are the same word. */
export function normalize(text: string): string {
	return text
		.normalize('NFD')
		.replace(/\p{Diacritic}/gu, '')
		.toLocaleLowerCase();
}

/** The translated keywords of a component; [] for one without. */
export function keywordsOf(id: AddonId, options?: { locale?: string }): string[] {
	return textOf(`addon_${id}_keywords`, '', undefined, options)
		.split(',')
		.map((word) => word.trim())
		.filter((word) => word !== '');
}

/**
 * Why a component matches a search: its name, else its description, else a
 * keyword (named, for "Found by the keyword …"). The first that matches wins.
 */
export type SearchHit =
	{ by: 'all' } | { by: 'name' } | { by: 'description' } | { by: 'keyword'; keyword: string };

/** The texts a search reads for one component. */
export interface SearchTexts {
	name: string;
	description: string;
	keywords: readonly string[];
}

/** The texts of a component as the catalogue shows them, in the current language. */
export function searchTexts(
	addon: Pick<AdminAddon, 'id' | 'nameKey' | 'descriptionKey'>
): SearchTexts {
	return {
		name: textOf(addon.nameKey, addon.id),
		description: textOf(addon.descriptionKey, ''),
		keywords: keywordsOf(addon.id)
	};
}

/**
 * Whether a component matches `query`, and by what: the query, trimmed and
 * normalized, is a part of the name, else of the description, else of a
 * keyword. An empty query matches everything; null when nothing matches.
 */
export function searchAddon(texts: SearchTexts, query: string): SearchHit | null {
	const wanted = normalize(query.trim());
	if (wanted === '') return { by: 'all' };
	if (normalize(texts.name).includes(wanted)) return { by: 'name' };
	if (normalize(texts.description).includes(wanted)) return { by: 'description' };
	const keyword = texts.keywords.find((word) => normalize(word).includes(wanted));
	return keyword === undefined ? null : { by: 'keyword', keyword };
}

/** Whether a component is in a category; "all" takes every component, an unknown one included. */
export function inCategory(id: AddonId, category: Category | 'all'): boolean {
	return category === 'all' || categoryOf(id) === category;
}
