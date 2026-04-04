# Tasks

## 1. Shared Repo Scaffold

- [x] 1.1 Add the initial Go module, package structure, and repo docs for
  `platform-observability`.
- [x] 1.2 Implement the backend observability config and runtime types,
  initialization contract, and shutdown handle with tests.
- [x] 1.3 Document the backend package usage, runtime modes, telemetry profile
  hook, and current Phase 2 limitations.

## 2. Backend API Integration

- [x] 2.1 Update `backend-api` config to load `OBS_TELEMETRY_PROFILE` and the
  shared service identity inputs needed by the new package.
- [x] 2.2 Initialize and shut down the shared observability runtime from API
  startup, and surface the shared startup metadata in logs and tests.
- [x] 2.3 Validate the shared repo and `backend-api`, then update the OpenSpec
  tasks and task-tracking docs to reflect the completed integration.
