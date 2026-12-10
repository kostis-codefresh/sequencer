-- Development and test data, never deployed: load it with `make db-seed`
-- after `make db-migrate-up`. goose runs it with -no-versioning, so it is not
-- recorded in goose_db_version, and every statement skips rows that already
-- exist, so running it again changes nothing.
--
-- No API keys here: log in and create one on the API keys page.

-- +goose Up
-- The GitHub account that owns the projects (id is the GitHub numeric ID).
INSERT INTO users (id, login) VALUES
    (39800303, 'kostis-codefresh')
ON CONFLICT DO NOTHING;

INSERT INTO projects (user_id, name, description, repo_url, website) VALUES
    (39800303, 'argo-rollouts', 'Progressive delivery controller for Kubernetes: blue-green and canary deployments with analysis and automated rollback', 'https://github.com/argoproj/argo-rollouts', 'https://argo-rollouts.readthedocs.io/'),
    (39800303, 'sequencer', 'Go task runner for YAML pipelines of shell tasks, with a web dashboard for projects, decisions, specs and epics', 'https://github.com/kostis-codefresh/sequencer', ''),
    (39800303, 'gw-plugin', 'Argo Rollouts traffic router plugin for the Kubernetes Gateway API', 'https://github.com/argoproj-labs/rollouts-plugin-trafficrouter-gatewayapi', 'https://rollouts-plugin-trafficrouter-gatewayapi.readthedocs.io/'),
    (39800303, 'octodoctor', 'Scans Argo CD installations for misconfigurations and anti-patterns, and reports findings (with --fail-on for CI gating)', 'https://github.com/OctopusDeploy/octodoctor-argocd', 'https://octodoctor-argocd.readthedocs.io/'),
    (39800303, 'rollout-extension', 'Argo CD UI extension that shows Argo Rollouts status and actions inside the Argo CD dashboard', 'https://github.com/argoproj-labs/rollout-extension', '')
ON CONFLICT (name) WHERE active DO NOTHING;
