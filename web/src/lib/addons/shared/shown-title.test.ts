import { describe, expect, it } from 'vitest';
import { shownTitle } from './repeat';

describe('shownTitle', () => {
	it('shows the title of an event or a reminder', () => {
		expect(shownTitle({ title: 'Dentiste' }, 'Sans titre')).toBe('Dentiste');
		expect(shownTitle({ title: 'Dentiste', untitled: false }, 'Sans titre')).toBe('Dentiste');
	});

	it('shows "Untitled" for one a device wrote without a title (#68)', () => {
		expect(shownTitle({ title: '', untitled: true }, 'Sans titre')).toBe('Sans titre');
		expect(shownTitle({ title: '—', untitled: true }, 'Untitled')).toBe('Untitled');
		expect(shownTitle({ title: '  ' }, 'Untitled')).toBe('Untitled');
	});
});
