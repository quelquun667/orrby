import { describe, expect, it } from 'vitest';
import { textOf } from './text.ts';
import {
	CATEGORIES,
	CATEGORY,
	categoryOf,
	inCategory,
	keywordsOf,
	normalize,
	searchAddon,
	type SearchTexts
} from './catalog.ts';

/*
 * The catalogue's search (1.13.0): without accents nor case, over the name,
 * then the description, then the keywords, and the category of each
 * component compiled into this version.
 */

/** The components of this version (internal/addons). */
const IDS = [
	'notes',
	'calendar',
	'reminders',
	'caldav',
	'history',
	'devices',
	'webdav',
	'sso',
	'entra',
	'ldap',
	'ntfsimport',
	'videopreviews',
	'convert'
];

/** The texts of a component as the French catalogue shows them. */
function french(id: string): SearchTexts {
	const locale = { locale: 'fr' };
	return {
		name: textOf(`addon_${id}_name`, id, undefined, locale),
		description: textOf(`addon_${id}_description`, '', undefined, locale),
		keywords: keywordsOf(id, locale)
	};
}

const matching = (query: string) => IDS.filter((id) => searchAddon(french(id), query) !== null);

describe('normalize', () => {
	it('drops the accents and the case', () => {
		expect(normalize('Événements')).toBe('evenements');
		expect(normalize('À FAIRE')).toBe('a faire');
		expect(normalize('Tâches')).toBe('taches');
	});
});

describe('searchAddon', () => {
	it('finds a word written without its accents', () => {
		expect(matching('evenements')).toContain('calendar');
		expect(matching('taches')).toContain('reminders');
	});

	it('finds a word whatever its case', () => {
		const found = matching('SYNC');
		expect(found).toEqual(expect.arrayContaining(['caldav', 'entra', 'ldap']));
		expect(found).not.toContain('notes');
	});

	it('finds by a keyword alone, and names it', () => {
		expect(searchAddon(french('ldap'), 'active directory')).not.toBeNull();
		const texts = {
			name: 'Entra ID',
			description: 'Microsoft accounts',
			keywords: ['synchronisation']
		};
		expect(searchAddon(texts, 'synchro')).toEqual({
			by: 'keyword',
			keyword: 'synchronisation'
		});
		expect(searchAddon(french('ntfsimport'), 'acl')).toEqual({ by: 'keyword', keyword: 'ACL' });
	});

	it('reads the name first, then the description, then the keywords', () => {
		const all = { name: 'Sync one', description: 'sync two', keywords: ['sync three'] };
		expect(searchAddon(all, 'sync')).toEqual({ by: 'name' });
		expect(searchAddon({ ...all, name: 'Other' }, 'sync')).toEqual({ by: 'description' });
		expect(searchAddon({ ...all, name: 'Other', description: 'other' }, 'sync')).toEqual({
			by: 'keyword',
			keyword: 'sync three'
		});
		expect(
			searchAddon(
				{ name: 'a', description: 'b', keywords: ['c', 'sync x', 'sync y'] },
				'SYNC'
			)
		).toEqual({ by: 'keyword', keyword: 'sync x' });
	});

	it('takes everything for an empty query, and trims it', () => {
		expect(searchAddon(french('notes'), '')).toEqual({ by: 'all' });
		expect(searchAddon(french('notes'), '   ')).toEqual({ by: 'all' });
		expect(searchAddon(french('notes'), '  notes ')).toEqual({ by: 'name' });
	});

	it('finds nothing for a word of no component', () => {
		expect(matching('imprimante')).toEqual([]);
	});
});

describe('the categories', () => {
	it('gives each component of this version a category, 4 + 3 + 4 + 2', () => {
		expect(Object.keys(CATEGORY).sort()).toEqual([...IDS].sort());
		const count = (category: string) => IDS.filter((id) => CATEGORY[id] === category).length;
		expect(CATEGORIES.map(count)).toEqual([4, 3, 4, 2]);
		expect(CATEGORIES).toEqual(['personal', 'files', 'accounts', 'tools']);
	});

	it('leaves a component unknown to this version without category nor keyword, under "All" only', () => {
		expect(categoryOf('future')).toBeNull();
		expect(categoryOf('toString')).toBeNull();
		expect(inCategory('future', 'all')).toBe(true);
		expect(CATEGORIES.some((category) => inCategory('future', category))).toBe(false);
		expect(keywordsOf('future')).toEqual([]);
		expect(inCategory('notes', 'personal')).toBe(true);
		expect(inCategory('notes', 'tools')).toBe(false);
	});

	it('has the name of each category and keywords for each component, in French and in English', () => {
		for (const locale of ['fr', 'en']) {
			for (const category of [...CATEGORIES, 'all']) {
				expect(
					textOf(`addons_category_${category}`, '', undefined, { locale }),
					category
				).not.toBe('');
			}
			for (const id of IDS)
				expect(keywordsOf(id, { locale }).length, `${id} ${locale}`).toBeGreaterThan(0);
		}
	});
});
