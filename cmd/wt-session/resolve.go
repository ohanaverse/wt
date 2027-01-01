package main

// allowReplace is the process-wide --replace mode: set once from the root
// command's flag and read by the launch paths (launchFilteredRemote, the
// picker, a slot profile's start). It is CLI mode state, not per-launch state.
var allowReplace bool
