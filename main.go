package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"

	"aura/internal/auth"
	"aura/internal/backups"
	"aura/internal/cli"
	"aura/internal/compose"
	"aura/internal/config"
	"aura/internal/console"
	"aura/internal/database"
	"aura/internal/files"
	"aura/internal/handlers"
	"aura/internal/modules"
	"aura/internal/registries"
	"aura/internal/repositories"
	"aura/internal/system"
	"aura/internal/timezone"
	"aura/internal/tlsconfig"
	"aura/internal/updates"
	"aura/internal/webhooks"
	"aura/web"
)

var version = "1.0.6"

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	if len(os.Args) > 1 {
		if err := cli.Run(cfg, os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	db, err := database.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()

	timezones := timezone.NewStore(db)
	if err := timezones.Load(); err != nil {
		log.Printf("timezone: %v", err)
	}

	store := backups.NewStore(db)
	runner := backups.NewRunner(store)
	if err := store.FailInterruptedRuns(); err != nil {
		log.Printf("backup runs: mark interrupted: %v", err)
	}
	if err := backups.RemoveLegacyCron(); err != nil {
		log.Printf("backup: remove legacy cron: %v", err)
	}

	tlsCfg, err := tlsconfig.NewStore(db).Config()
	if err != nil {
		log.Fatalf("tls: %v", err)
	}

	sessions := auth.NewSessionStore(db)
	passwords := auth.NewPasswordStore(db)
	if !passwords.IsSet() {
		log.Printf("No password set, open /setup to create one")
	}
	moduleStore := modules.NewStore(db)
	if err := moduleStore.Load(passwords.IsSet()); err != nil {
		log.Printf("modules: %v", err)
	}
	repos := repositories.NewStore(db)
	git := repositories.NewGit()
	webhookStore := webhooks.NewStore(db)
	if err := webhookStore.FailInterruptedRuns(); err != nil {
		log.Printf("webhook runs: mark interrupted: %v", err)
	}
	if err := webhookStore.PruneAllRuns(); err != nil {
		log.Printf("webhook runs: prune: %v", err)
	}
	composeStore := compose.NewStore(db)
	composeDocker := compose.NewDocker()
	hookRunner := webhooks.NewRunner(webhookStore, repos, git, composeStore, composeDocker)
	hookRunner.Start()
	backups.NewScheduler(runner).Start()
	registryStore := registries.NewStore(db)
	registryAuth := registries.NewAuthenticator(registryStore)
	registryAuth.Start()
	updates.Init(version)
	h := handlers.New(cfg, sessions, passwords, web.Templates(version), store, runner, files.New(cfg.FilesRoot), repos, git, composeStore, composeDocker, console.NewStore(db), timezones, webhookStore, hookRunner, registryStore, registryAuth, moduleStore)
	protected := func(fn http.HandlerFunc) http.Handler { return auth.RequireAuth(sessions, fn) }
	webServer := func(fn http.HandlerFunc) http.Handler {
		return protected(func(w http.ResponseWriter, r *http.Request) {
			if !modules.WebServerEnabled() {
				http.NotFound(w, r)
				return
			}
			fn(w, r)
		})
	}

	docker := func(fn http.HandlerFunc) http.Handler {
		return protected(func(w http.ResponseWriter, r *http.Request) {
			if !modules.DockerEnabled() {
				http.NotFound(w, r)
				return
			}
			fn(w, r)
		})
	}

	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", web.Static()))
	mux.HandleFunc("GET /login", h.LoginForm)
	mux.HandleFunc("POST /login", h.Login)
	mux.HandleFunc("POST /logout", h.Logout)
	mux.HandleFunc("GET /setup", h.SetupForm)
	mux.HandleFunc("POST /setup", h.Setup)
	mux.HandleFunc("POST /setup/checks", h.SetupChecks)
	mux.Handle("GET /{$}", protected(h.Dashboard))
	mux.Handle("GET /system/usage", protected(h.SystemUsage))

	mux.Handle("GET /metrics", protected(h.Metrics))
	mux.Handle("GET /metrics/stats", protected(h.MetricsStats))

	mux.Handle("GET /backups", protected(h.BackupsIndex))
	mux.Handle("GET /backups/create", protected(h.BackupsCreate))
	mux.Handle("POST /backups", protected(h.BackupsStore))
	mux.Handle("GET /backups/{id}", protected(h.BackupsShow))
	mux.Handle("POST /backups/{id}/run", protected(h.BackupsRun))
	mux.Handle("POST /backups/{id}/status", protected(h.BackupsStatus))
	mux.Handle("GET /backups/{id}/edit", protected(h.BackupsEdit))
	mux.Handle("POST /backups/{id}", protected(h.BackupsUpdate))
	mux.Handle("POST /backups/{id}/delete", protected(h.BackupsDelete))

	mux.Handle("GET /containers", docker(h.ContainersIndex))
	mux.Handle("GET /containers/list", docker(h.ContainersList))
	mux.Handle("POST /containers/create", docker(h.ContainersCreate))
	mux.Handle("POST /containers/{id}/start", docker(h.ContainersStart))
	mux.Handle("GET /containers/{id}", docker(h.ContainersShow))
	mux.Handle("POST /containers/{id}/stop", docker(h.ContainersStop))
	mux.Handle("POST /containers/{id}/restart", docker(h.ContainersRestart))
	mux.Handle("POST /containers/{id}/delete", docker(h.ContainersRemove))
	mux.Handle("POST /containers/{id}/kill", docker(h.ContainersKill))
	mux.Handle("POST /containers/{id}/redeploy", docker(h.ContainersRedeploy))
	mux.Handle("GET /containers/{id}/logs", docker(h.ContainersLogs))
	mux.Handle("GET /containers/{id}/shell", docker(h.ContainersShell))

	mux.Handle("GET /volumes", docker(h.VolumesIndex))
	mux.Handle("POST /volumes", docker(h.VolumesStore))
	mux.Handle("POST /volumes/{name}/delete", docker(h.VolumesDelete))

	mux.Handle("GET /images", docker(h.ImagesIndex))
	mux.Handle("POST /images/pull", docker(h.ImagesPull))
	mux.Handle("POST /images/repull", docker(h.ImagesRepull))
	mux.Handle("POST /images/upload", docker(h.ImagesUpload))
	mux.Handle("POST /images/tag", docker(h.ImagesTag))
	mux.Handle("GET /images/export", docker(h.ImagesExport))
	mux.Handle("POST /images/remove", docker(h.ImagesRemove))
	mux.Handle("GET /registries", docker(h.RegistriesIndex))
	mux.Handle("GET /registries/create", docker(h.RegistriesCreate))
	mux.Handle("POST /registries", docker(h.RegistriesStore))
	mux.Handle("GET /registries/{id}/edit", docker(h.RegistriesEdit))
	mux.Handle("POST /registries/{id}", docker(h.RegistriesUpdate))
	mux.Handle("POST /registries/{id}/delete", docker(h.RegistriesDelete))
	mux.Handle("POST /registries/test", docker(h.RegistriesTestForm))
	mux.Handle("POST /registries/{id}/test", docker(h.RegistriesTest))

	mux.Handle("GET /files", protected(h.FilesIndex))
	mux.Handle("GET /files/content", protected(h.FilesContent))
	mux.Handle("GET /files/browse", protected(h.FilesBrowse))
	mux.Handle("GET /files/download", protected(h.FilesDownload))
	mux.Handle("GET /files/download-zip", protected(h.FilesDownloadZip))
	mux.Handle("POST /files/copy", protected(h.FilesCopy))
	mux.Handle("POST /files/move", protected(h.FilesMove))
	mux.Handle("POST /files/create", protected(h.FilesCreate))
	mux.Handle("POST /files/rename", protected(h.FilesRename))
	mux.Handle("POST /files/delete", protected(h.FilesDelete))
	mux.Handle("POST /files/save", protected(h.FilesSave))

	mux.Handle("GET /web-server", webServer(h.WebServerIndex))
	mux.Handle("GET /web-server/create", webServer(h.WebServerCreate))
	mux.Handle("POST /web-server", webServer(h.WebServerStore))
	mux.Handle("GET /web-server/{name}/edit", webServer(h.WebServerEdit))
	mux.Handle("POST /web-server/{name}", webServer(h.WebServerUpdate))
	mux.Handle("POST /web-server/{name}/enable", webServer(h.WebServerEnable))
	mux.Handle("POST /web-server/{name}/disable", webServer(h.WebServerDisable))
	mux.Handle("POST /web-server/{name}/delete", webServer(h.WebServerDelete))
	mux.Handle("POST /web-server/{name}/ssl", webServer(h.WebServerSSL))
	mux.Handle("GET /web-server/{name}/logs", webServer(h.WebServerLogs))

	mux.Handle("GET /cron", protected(h.CronIndex))
	mux.Handle("POST /cron", protected(h.CronStore))
	mux.Handle("GET /cron/crontab", protected(h.CronCrontab))
	mux.Handle("POST /cron/crontab", protected(h.CronCrontabSave))
	mux.Handle("POST /cron/{id}", protected(h.CronUpdate))
	mux.Handle("POST /cron/{id}/delete", protected(h.CronDelete))
	mux.Handle("GET /cron/{id}/logs", protected(h.CronLogs))

	mux.Handle("GET /sites", protected(h.SitesIndex))
	mux.Handle("GET /sites/list", protected(h.SitesList))
	mux.Handle("POST /sites/check-all", protected(h.SitesCheckAll))
	mux.Handle("POST /sites/{hostname}/check", protected(h.SitesCheck))
	mux.Handle("POST /sites/{hostname}/start", protected(h.SitesStart))
	mux.Handle("POST /sites/{hostname}/stop", protected(h.SitesStop))
	mux.Handle("POST /sites/{hostname}/restart", protected(h.SitesRestart))
	mux.Handle("GET /sites/{hostname}/logs", protected(h.SitesLogs))

	mux.Handle("GET /services", protected(h.ServicesIndex))
	mux.Handle("GET /services/list", protected(h.ServicesList))
	mux.Handle("POST /services", protected(h.ServicesStore))
	mux.Handle("GET /services/{name}/status", protected(h.ServicesStatus))
	mux.Handle("GET /services/{name}/definition", protected(h.ServicesDefinition))
	mux.Handle("POST /services/{name}", protected(h.ServicesUpdate))
	mux.Handle("POST /services/{name}/start", protected(h.ServicesStart))
	mux.Handle("POST /services/{name}/stop", protected(h.ServicesStop))
	mux.Handle("POST /services/{name}/restart", protected(h.ServicesRestart))
	mux.Handle("POST /services/{name}/enable", protected(h.ServicesEnable))
	mux.Handle("POST /services/{name}/disable", protected(h.ServicesDisable))
	mux.Handle("POST /services/{name}/delete", protected(h.ServicesDelete))

	mux.Handle("GET /logs", protected(h.LogsIndex))
	mux.Handle("GET /logs/list", protected(h.LogsList))

	mux.Handle("GET /repositories", protected(h.RepositoriesIndex))
	mux.Handle("GET /repositories/create", protected(h.RepositoriesCreate))
	mux.Handle("POST /repositories", protected(h.RepositoriesStore))
	mux.Handle("GET /repositories/{id}", protected(h.RepositoriesShow))
	mux.Handle("GET /repositories/{id}/edit", protected(h.RepositoriesEdit))
	mux.Handle("POST /repositories/{id}", protected(h.RepositoriesUpdate))
	mux.Handle("POST /repositories/{id}/key", protected(h.RepositoriesKey))
	mux.Handle("POST /repositories/{id}/clone", protected(h.RepositoriesClone))
	mux.Handle("POST /repositories/{id}/pull", protected(h.RepositoriesPull))
	mux.Handle("POST /repositories/{id}/checkout", protected(h.RepositoriesCheckout))
	mux.Handle("POST /repositories/{id}/delete", protected(h.RepositoriesDelete))

	mux.Handle("GET /projects", http.RedirectHandler("/compose", http.StatusMovedPermanently))
	mux.Handle("GET /compose", docker(h.ComposeIndex))
	mux.Handle("GET /compose/create", docker(h.ComposeCreate))
	mux.Handle("POST /compose", docker(h.ComposeStore))
	mux.Handle("GET /compose/{id}", docker(h.ComposeShow))
	mux.Handle("GET /compose/{id}/edit", docker(h.ComposeEdit))
	mux.Handle("POST /compose/{id}", docker(h.ComposeUpdate))
	mux.Handle("POST /compose/{id}/pull", docker(h.ComposePull))
	mux.Handle("POST /compose/{id}/settings", docker(h.ComposeSettings))
	mux.Handle("POST /compose/{id}/deploy", docker(h.ComposeDeploy))
	mux.Handle("POST /compose/{id}/down", docker(h.ComposeDown))
	mux.Handle("POST /compose/{id}/delete", docker(h.ComposeDelete))

	mux.Handle("GET /webhooks", protected(h.WebhooksIndex))
	mux.Handle("POST /webhooks", protected(h.WebhooksStore))
	mux.Handle("GET /webhooks/{id}", protected(h.WebhooksShow))
	mux.Handle("POST /webhooks/{id}", protected(h.WebhooksUpdate))
	mux.Handle("POST /webhooks/{id}/delete", protected(h.WebhooksDelete))
	mux.Handle("POST /webhooks/{id}/token", protected(h.WebhooksRegenerate))
	mux.Handle("POST /webhooks/{id}/tasks", protected(h.WebhookTasksStore))
	mux.Handle("POST /webhooks/{id}/tasks/order", protected(h.WebhookTasksOrder))
	mux.Handle("POST /webhooks/{id}/tasks/{task}", protected(h.WebhookTasksUpdate))
	mux.Handle("POST /webhooks/{id}/tasks/{task}/delete", protected(h.WebhookTasksDelete))

	mux.Handle("GET /console", protected(h.ConsoleIndex))
	mux.Handle("GET /console/shell", protected(h.ConsoleShell))
	mux.Handle("GET /console/commands", protected(h.ConsoleCommandsIndex))
	mux.Handle("POST /console/commands", protected(h.ConsoleCommandsStore))
	mux.Handle("POST /console/commands/{id}", protected(h.ConsoleCommandsUpdate))
	mux.Handle("POST /console/commands/{id}/delete", protected(h.ConsoleCommandsDelete))

	mux.Handle("GET /settings", protected(h.SettingsIndex))
	mux.Handle("POST /settings/checks", protected(h.SettingsChecks))
	mux.Handle("POST /settings", protected(h.SettingsSave))
	mux.Handle("POST /settings/web-server", protected(h.SettingsEnableWebServer))
	mux.Handle("POST /settings/docker", protected(h.SettingsEnableDocker))
	mux.Handle("POST /settings/updates/check", protected(h.SettingsCheckUpdates))
	mux.Handle("POST /settings/updates/install", protected(h.SettingsInstallUpdate))
	mux.Handle("GET /settings/updates/status", protected(h.SettingsUpdateStatus))

	hooks := http.NewServeMux()
	hooks.HandleFunc("POST /hooks/{token}", h.WebhookReceive)
	hooks.HandleFunc("GET /hooks/{token}", h.WebhookReceive)
	host := system.PublicIP()
	webhookAddr := ":" + cfg.WebhookPort
	go func() {
		log.Printf("Aura webhooks listening on https://%s", net.JoinHostPort(host, cfg.WebhookPort))
		if err := tlsconfig.Serve(webhookAddr, hooks, tlsCfg); err != nil {
			log.Printf("webhook server: %v", err)
		}
	}()

	addr := ":" + cfg.Port
	log.Printf("Aura %s listening on https://%s", version, net.JoinHostPort(host, cfg.Port))
	log.Fatal(tlsconfig.Serve(addr, mux, tlsCfg))
}
