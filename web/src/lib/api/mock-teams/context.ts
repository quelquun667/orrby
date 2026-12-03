import type { User } from '../types.ts';

/*
 * What the mock of each part of `api.teams` takes from the mock API
 * (mock.ts): its latency, its clock and its people. Each part keeps its own
 * state in memory, in its own file (a reload starts from the demo).
 */
export interface MockTeamsContext {
	/** The mock's latency; call it first in each method, as mock.ts does. */
	delay(): Promise<void>;
	/** The mock's clock, in epoch ms. */
	now(): number;
	/** Every account, as GET /admin/users lists them. */
	users(): readonly User[];
	/** The signed-in person; 401 `unauthenticated` without one. */
	signedIn(): User;
	/** The signed-in administrator; 401 without a session, 403 `forbidden` for anyone else. */
	admin(): User;
}
