// Keeps fullstacked.go out of the core module: it is only built from inside
// the TypeScript submodule, where link.mjs copies it (see link.mjs).
module fullstackedorg/fullstacked/build/typescript

go 1.27
