/**
 * A fixed folder of fake entries, the one of the validated mockups, for the
 * unit tests of the explorer's logic. The app itself runs on the API (the
 * mock of `npm run dev:mock` has its own demo files, api/mock-files.ts).
 * Dates are built from an explicit "now" so tests can pin it.
 */
import type { FileEntry } from '#lib/files/model.ts';

const MINUTE = 60_000;
const DAY = 24 * 60 * MINUTE;
const MB = 1024 ** 2;
const KB = 1024;

type Seed = Omit<
	FileEntry,
	'modifiedAt' | 'createdAt' | 'spaceId' | 'parentId' | 'mime' | 'thumbnail'
> & {
	modifiedMinutesAgo: number;
	createdDaysAgo: number;
};

const SEEDS: Seed[] = [
	{
		id: 'maquettes',
		kind: 'folder',
		name: 'Maquettes',
		bytes: 0,
		format: '',
		itemCount: 14,
		modifiedMinutesAgo: 120,
		createdDaysAgo: 61
	},
	{
		id: 'lisbonne',
		kind: 'folder',
		name: 'Photos Lisbonne',
		bytes: 0,
		format: '',
		itemCount: 86,
		shared: true,
		modifiedMinutesAgo: 1500,
		createdDaysAgo: 43
	},
	{
		id: 'factures',
		kind: 'folder',
		name: 'Factures',
		bytes: 0,
		format: '',
		itemCount: 23,
		starred: true,
		modifiedMinutesAgo: 15000,
		createdDaysAgo: 312
	},
	{
		id: 'rapport',
		kind: 'pdf',
		name: 'rapport-annuel-2026.pdf',
		bytes: 2.4 * MB,
		format: 'PDF',
		modifiedMinutesAgo: 1600,
		createdDaysAgo: 12
	},
	{
		id: 'img4821',
		kind: 'image',
		name: 'IMG_4821.heic',
		bytes: 3.1 * MB,
		format: 'HEIC',
		modifiedMinutesAgo: 2900,
		createdDaysAgo: 2
	},
	{
		id: 'logo',
		kind: 'image',
		name: 'logo-orrby.svg',
		bytes: 18 * KB,
		format: 'SVG',
		modifiedMinutesAgo: 2950,
		createdDaysAgo: 15
	},
	{
		id: 'montage',
		kind: 'video',
		name: 'interview-montage-version-longue-v3.mp4',
		bytes: 412 * MB,
		format: 'MP4',
		modifiedMinutesAgo: 4300,
		createdDaysAgo: 5
	},
	{
		id: 'budget',
		kind: 'sheet',
		name: 'budget-2026.xlsx',
		bytes: 96 * KB,
		format: 'XLSX',
		modifiedMinutesAgo: 5800,
		createdDaysAgo: 313
	},
	{
		id: 'main',
		kind: 'code',
		name: 'main.go',
		bytes: 4 * KB,
		format: 'Go',
		modifiedMinutesAgo: 7200,
		createdDaysAgo: 56
	},
	{
		id: 'sauvegarde',
		kind: 'archive',
		name: 'sauvegarde-photos-2025.zip',
		bytes: 380 * MB,
		format: 'ZIP',
		modifiedMinutesAgo: 21000,
		createdDaysAgo: 17
	},
	{
		id: 'notes',
		kind: 'doc',
		name: 'notes-reunion.md',
		bytes: 3 * KB,
		format: 'Markdown',
		modifiedMinutesAgo: 24000,
		createdDaysAgo: 18
	}
];

/** The files of "Mes fichiers / Projets / 2026", dated relative to `now`. */
export function createMockFiles(now: Date): FileEntry[] {
	return SEEDS.map(({ modifiedMinutesAgo, createdDaysAgo, ...entry }) => ({
		...entry,
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'none',
		modifiedAt: new Date(now.getTime() - modifiedMinutesAgo * MINUTE),
		createdAt: new Date(now.getTime() - createdDaysAgo * DAY)
	}));
}
