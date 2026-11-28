import { createRequire } from 'node:module'
import { dirname, resolve } from 'node:path'

const require = createRequire(import.meta.url)
// link 安装在 profile 外，优先使用当前 DSH Host 的 schema 版本。
const schemaPaths = [import.meta.dirname]
if (process.argv[1]) schemaPaths.unshift(dirname(resolve(process.argv[1])))
export const Schema = require(require.resolve('@deepseek-ai/schemastery', { paths: schemaPaths }))
