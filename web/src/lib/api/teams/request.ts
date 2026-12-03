/**
 * How a part of `api.teams` calls the server: the `request` of client.ts,
 * with its base path, its JSON and its errors (an ApiError on any error
 * answer). Given to each part by `createHttpTeams`.
 */
export type TeamsRequest = <T>(method: string, path: string, body?: unknown) => Promise<T>;
