/** The automatic install command is requested once per key for the page's lifetime; each test is a fresh page. */
import { beforeEach } from 'vitest'
import { resetAutoInstallCodeClaims } from '@/lib/connect'

beforeEach(() => resetAutoInstallCodeClaims())
