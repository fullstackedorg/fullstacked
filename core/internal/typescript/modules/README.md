Packages tsc finds in any project's `node_modules`, without them being there.

`fullstacked/` has the types of the core's modules (`fullstacked/git`…). `npm run build` writes it from `core/internal/bundle/lib` (see `generate-lib-types.ts`): it isn't committed.
