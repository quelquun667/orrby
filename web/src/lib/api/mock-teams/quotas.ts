import { normalPattern } from '#lib/admin/quotas.ts';
import { ApiError } from '../client.ts';
import type { QuotasApi } from '../teams/quotas.ts';
import type { FieldErrors, FileTypeRule, QuotaDefaults } from '../types.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.quotas (#274), for `npm run dev:mock` and the tests:
 * the same rules as the contract (types.ts, "Teams: quotas" and "Teams: file type filtering"), kept in memory.
 * This file belongs to #274 alone.
 */

const MAX_BYTES = Number.MAX_SAFE_INTEGER;

type RuleInput = Omit<FileTypeRule, 'id' | 'createdAt'>;

export function mockQuotas(context: MockTeamsContext): QuotasApi {
	let defaults: QuotaDefaults = { defaultBytes: null, alertPercent: 90, fullMode: 'block' };
	let nextId = 3;
	const day = new Date(context.now() - 86_400_000).toISOString();
	let rules: FileTypeRule[] = [
		{
			id: 1,
			scope: 'server',
			groupId: null,
			spaceId: null,
			kind: 'extension',
			pattern: 'exe',
			effect: 'deny',
			createdAt: day
		},
		{
			id: 2,
			scope: 'server',
			groupId: null,
			spaceId: null,
			kind: 'mime',
			pattern: 'application/x-msdownload',
			effect: 'deny',
			createdAt: day
		}
	];
	const invalid = (fields: FieldErrors) =>
		new ApiError(422, 'validation', 'Some fields are invalid.', { fields });
	const copy = () => ({ rules: rules.map((r) => ({ ...r })), refused30d: 3 });
	return {
		async defaults() {
			await context.delay();
			context.admin();
			return { ...defaults };
		},
		async saveDefaults(patch) {
			await context.delay();
			context.admin();
			const fields: FieldErrors = {};
			const next = { ...defaults };
			if ('defaultBytes' in patch) {
				const v = patch.defaultBytes;
				if (v === null || v === undefined) next.defaultBytes = null;
				else if (Number.isInteger(v) && v >= 0 && v <= MAX_BYTES) next.defaultBytes = v;
				else fields.defaultBytes = 'invalid';
			}
			if (patch.alertPercent !== undefined) {
				const v = patch.alertPercent;
				if (Number.isInteger(v) && v >= 1 && v <= 100) next.alertPercent = v;
				else fields.alertPercent = 'invalid';
			}
			if (patch.fullMode !== undefined) {
				if (patch.fullMode === 'block' || patch.fullMode === 'warn')
					next.fullMode = patch.fullMode;
				else fields.fullMode = 'invalid';
			}
			if (Object.keys(fields).length > 0) throw invalid(fields);
			defaults = next;
			return { ...defaults };
		},
		async fileTypes() {
			await context.delay();
			context.admin();
			return copy();
		},
		async saveFileTypes(body) {
			await context.delay();
			context.admin();
			const fields: FieldErrors = {};
			const seen = new Set<string>();
			const wanted: RuleInput[] = [];
			body.rules.forEach((rule, i) => {
				const at = `rules.${i}.`;
				const n = normalPattern(rule.kind, rule.pattern);
				if ('code' in n) {
					fields[at + 'pattern'] = n.code;
					return;
				}
				if ((rule.scope === 'group') !== (rule.groupId !== null)) {
					fields[at + 'groupId'] = 'invalid';
					return;
				}
				if ((rule.scope === 'space') !== (rule.spaceId !== null)) {
					fields[at + 'spaceId'] = 'invalid';
					return;
				}
				const key = [rule.scope, rule.groupId, rule.spaceId, rule.kind, n.pattern].join(
					'|'
				);
				if (seen.has(key)) {
					fields[at + 'pattern'] = 'taken';
					return;
				}
				seen.add(key);
				wanted.push({ ...rule, pattern: n.pattern });
			});
			if (Object.keys(fields).length > 0) throw invalid(fields);
			const keyOf = (r: RuleInput) =>
				[r.scope, r.groupId, r.spaceId, r.kind, r.pattern, r.effect].join('|');
			const kept = new Map(rules.map((r) => [keyOf(r), r]));
			const now = new Date(context.now()).toISOString();
			rules = wanted.map((r) => kept.get(keyOf(r)) ?? { ...r, id: nextId++, createdAt: now });
			return copy();
		}
	};
}
