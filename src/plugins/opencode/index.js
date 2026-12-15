// OpenCode 2 honors package.json `exports` and loads `plugin.js` directly.
// Keep this re-export as a legacy fallback for loaders that resolve
// `<dir>/server` or `<dir>/index` only.
export { default } from './plugin.js';
