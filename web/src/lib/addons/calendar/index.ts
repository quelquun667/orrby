import { MOCK_API } from '#lib/api/index.ts';
import { createCalendarApi } from './client.ts';
import { createMockCalendarApi } from './mock.ts';
import type { CalendarApi } from './types';

/**
 * The Calendar API the screens use: the real one, or the in-memory one for
 * `npm run dev:mock`. Only the Calendar chunk imports this file.
 */
export const calendarApi: CalendarApi = MOCK_API ? createMockCalendarApi() : createCalendarApi();
