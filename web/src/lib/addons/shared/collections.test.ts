import { describe, expect, it } from 'vitest';
import {
	PALETTE,
	colourOf,
	defaultOf,
	displayName,
	groups,
	shownIds,
	writable,
	type ColumnItem
} from './collections.ts';

const item = (over: Partial<ColumnItem>): ColumnItem => ({
	id: 'a',
	name: 'Perso',
	legacy: false,
	colour: 'teal',
	level: 'owner',
	owner: null,
	hidden: false,
	myColour: null,
	ordering: 0,
	shared: 0,
	...over
});

describe('calendars and lists, in common', () => {
	it('has the seven colours of the server', () => {
		expect(Object.keys(PALETTE)).toEqual([
			'teal',
			'blue',
			'green',
			'amber',
			'red',
			'violet',
			'grey'
		]);
	});

	it('groups mine apart from the shared ones, each in the order the person set', () => {
		const list = [
			item({ id: 'c', ordering: 3, owner: { id: 2, name: 'sam' }, level: 'read' }),
			item({ id: 'b', ordering: 1 }),
			item({ id: 'a', ordering: 0 })
		];
		const { mine, shared } = groups(list);
		expect(mine.map((i) => i.id)).toEqual(['a', 'b']);
		expect(shared.map((i) => i.id)).toEqual(['c']);
	});

	it('shows the default name for one never named, and the person colour before the owner one', () => {
		expect(displayName(item({ name: '' }), 'Calendar')).toBe('Calendar');
		expect(displayName(item({ name: 'Travail' }), 'Calendar')).toBe('Travail');
		expect(colourOf(item({ colour: 'blue', myColour: 'red' }))).toBe('red');
		expect(colourOf(item({ colour: 'blue' }))).toBe('blue');
	});

	it('asks for the shown ones only, and adds to the ones that may be written', () => {
		const list = [
			item({ id: 'a', legacy: true }),
			item({ id: 'b', hidden: true }),
			item({ id: 'c', level: 'read', owner: { id: 2, name: 'sam' } }),
			item({ id: 'd', level: 'edit', owner: { id: 3, name: 'kim' } })
		];
		expect(shownIds(list)).toEqual(['a', 'c', 'd']);
		expect(writable(list).map((i) => i.id)).toEqual(['a', 'b', 'd']);
		expect(defaultOf(list)?.id).toBe('a');
	});
});
