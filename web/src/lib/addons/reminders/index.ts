import { MOCK_API } from '#lib/api/index.ts';
import { createRemindersApi } from './client.ts';
import { createMockRemindersApi } from './mock.ts';
import type { RemindersApi } from './types';

/**
 * The Reminders API the screens use: the real one, or the in-memory one for
 * `npm run dev:mock`. Only the Reminders chunk imports this file.
 */
export const remindersApi: RemindersApi = MOCK_API
	? createMockRemindersApi()
	: createRemindersApi();
