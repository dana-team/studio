package main

// Adapters register themselves with internal/registry when imported. Adding a
// provider means adding its package and one blank import here.

import (
	_ "github.com/dana-team/studio/internal/adapters/accesssync/namespacegitlab"
	_ "github.com/dana-team/studio/internal/adapters/appauth/broker"
	_ "github.com/dana-team/studio/internal/adapters/builder/imagebuild"
	_ "github.com/dana-team/studio/internal/adapters/credentials/shared"
	_ "github.com/dana-team/studio/internal/adapters/git/gitlab"
	_ "github.com/dana-team/studio/internal/adapters/model/openai"
	_ "github.com/dana-team/studio/internal/adapters/preview/workspacecapp"
	_ "github.com/dana-team/studio/internal/adapters/runtime/capp"
	_ "github.com/dana-team/studio/internal/adapters/store/sqlite"
	_ "github.com/dana-team/studio/internal/adapters/template/tsreacthono"
)
