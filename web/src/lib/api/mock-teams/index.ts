import type { TeamsApi } from '../teams/index.ts';
import { mockAccess } from './access.ts';
import { mockAudit } from './audit.ts';
import type { MockTeamsContext } from './context.ts';
import { mockGroups } from './groups.ts';
import { mockOverview } from './overview.ts';
import { mockPasswords } from './passwords.ts';
import { mockQuotas } from './quotas.ts';
import { mockTokens } from './tokens.ts';

/** The mock of `api.teams`, wired once for all by #271 (see teams/index.ts). */
export function createMockTeams(context: MockTeamsContext): TeamsApi {
	const groups = mockGroups(context);
	return {
		groups,
		access: mockAccess(context),
		quotas: mockQuotas(context),
		passwords: mockPasswords(context),
		tokens: mockTokens(context),
		audit: mockAudit(context),
		overview: mockOverview(context, groups)
	};
}
