![Aura logo](https://github.com/hyvr-official/Aura/blob/master/art/cover.png?raw=true)
**Aura** is a web-based control panel for managing an Ubuntu server from your browser. It lets you manage Docker containers, Git repositories, Nginx sites, backups, files and more, all in one place. Aura is written in Go and uses HTML, Javascript for the UI. It ships as a **single binary** with all templates and assets built in. It stores its data in a local SQLite database and runs on port **8445**, with webhooks received on a separate port **8600**.

## :zap: Features

- **Dashboard**: live system stats such as CPU, memory and disk usage.
- **Docker Containers**: list, create, start, stop, restart, kill and delete containers, redeploy a container with the latest version of its image, view logs and open an interactive shell.
- **Docker Volumes**: create and delete volumes.
- **Docker Images**: list, pull, upload, tag, export and remove images.
- **Docker Registries**: store credentials for Docker Hub, AWS ECR and other registries, test each connection, and stay logged in automatically so private images can be pulled.
- **Compose**: deploy Docker Compose stacks from your repositories with pull, deploy and down actions.
- **Git Repositories**: clone, pull and switch branches, with a separate SSH deploy key for each private repository, and HTTPS cloning for public repositories.
- **Web Server (Nginx)**: create, edit, enable and disable sites, get free SSL certificates with Certbot and view site logs.
- **Services**: list systemd services with their state and auto start setting, start, stop, restart, enable or disable auto start, view status and logs in a modal, and create, edit and delete your own services.
- **Logs**: view the system journal like journalctl, with filters for date and time range, unit, level and text search, an option to show only Aura's own logs, and a live refresh mode.
- **Webhooks**: secret URLs that run an ordered list of tasks when called, such as running commands, pulling a repository, starting, restarting or stopping a container, redeploying a container, pulling an image and bringing a compose file up or down, with a history of every run.
- **Backups**: scheduled backups (daily, weekly or monthly at a chosen time in the configured timezone by the built-in scheduler) stored locally or on AWS S3, with automatic cleanup of old backups, run history and manual runs.
- **Cron Jobs**: view all server cron jobs, create, edit and delete jobs in user crontabs, see live output logs for jobs saved through Aura, and edit crontabs directly in a raw editor with syntax highlighting.
- **File Manager**: browse, create, rename, edit, copy, move, delete and download files on the server, download folders as zip files and copy file paths.
- **Console**: a web terminal for the server, plus saved commands you can run again later.
- **Settings**: check for and install Aura updates, set the timezone and time format, turn the Docker and web server features on or off, and see system checks that show the status of every required package and service.
- **Dark, responsive UI**: works on desktop, tablet and mobile.

## :camera: Screenshots

<table>
  <tr>
    <td><img src="https://github.com/hyvr-official/Aura/blob/master/art/screenshot-1.png?raw=true" alt="Aura screenshot 1"></td>
    <td><img src="https://github.com/hyvr-official/Aura/blob/master/art/screenshot-2.png?raw=true" alt="Aura screenshot 2"></td>
    <td><img src="https://github.com/hyvr-official/Aura/blob/master/art/screenshot-3.png?raw=true" alt="Aura screenshot 3"></td>
  </tr>
</table>

## :gear: Requirements

- Ubuntu server (x86_64 or arm64)
- Root or `sudo` access
- systemd

## :rocket: Installation & usage

### Install

Download the install script and run it as root:

```bash
wget -O install.sh https://raw.githubusercontent.com/hyvr-official/Aura/master/install.sh && sudo bash install.sh
```

To install a specific version instead of the latest, pass the version as an argument:

```bash
wget -O install.sh https://raw.githubusercontent.com/hyvr-official/Aura/master/install.sh && sudo bash install.sh v1.0.4
```

The script will:

1. Download the latest Aura release (or the version you passed) for your server's architecture.
2. Install it to `/opt/aura`.
3. Create and start the `aura` systemd service.
4. Print the URL to finish the setup.

### Automatic dependency setup

You don't need to install anything else by hand. Each time Aura starts, it checks for the tools it needs and **installs any that are missing** using `apt`:

- Docker with Docker Compose v2 (optional)
- Git
- Nginx (optional)
- Certbot with the Nginx plugin (optional)
- Cron
- 7-Zip (`p7zip-full`)
- OpenSSH client

Docker is only installed if you choose it during the first-time setup. If you skip it, the Compose, Containers, Volumes, Images and Registries modules are hidden. Nginx and Certbot are only installed if you choose the web server during the first-time setup. You can turn either one on later from **Settings**. Aura also makes sure the Docker and Nginx services are running when they are enabled. You can see the results, and run the checks again, from the **Settings** page.

### First-time setup

1. Open `https://<your-server-ip>:8445/setup` in your browser. Aura generates a self-signed certificate on first start and stores it in its database, so your browser will show a certificate warning that you need to accept. Plain `http://` requests are redirected to `https://`.
2. Create your admin password.
3. Log in and start managing your server.

### Managing the service

Useful commands:

```bash
systemctl status aura      # Check the service status
journalctl -u aura -f      # Follow the logs
systemctl restart aura     # Restart Aura
```

### Reset the password

If you forget your admin password, run this command on the server to set a new one:

```bash
sudo /opt/aura/aura reset-password
```

It asks for the new password twice and signs out all active sessions. You don't need to restart Aura afterwards. Log in again with the new password.

### Uninstall

To remove Aura from the server, run:

```bash
sudo /opt/aura/aura uninstall
```

It stops and removes the Aura service and deletes `/opt/aura` (including the database) and the Aura logs. Add `--yes` to skip the confirmation. Nginx sites, cron jobs, services, projects and files you created with Aura are left untouched.

### Update

Aura checks for new releases in the background and shows an indicator when an update is available. To update Aura, use the update option on the **Settings** page.

## :lock: Security

Aura gives full control over your server, so it is important to protect the panel. We recommend the following:

1. **Allow only your own IP address to access the panel.** Restrict the panel port in your firewall (or cloud provider security group) so that only your trusted IP can reach it. This greatly reduces the chance of unauthorized access and brute-force attempts.
2. **Use a trusted certificate.** Aura serves HTTPS with a self-signed certificate. For a certificate browsers trust, put Nginx in front of Aura and serve the panel with a free Let's Encrypt certificate.
3. **Open the webhook port only if you need it.** Webhooks are received on port 8600. Keep it closed if you don't use webhooks, and otherwise allow only the services that call them.

## :hammer_and_wrench: How to build
You can build the binaries or do development of Aura by following the below steps. Aura is build fully on Golang and Goreleaser is used for building releases. So you should install latest version of Go from [here](https://go.dev/doc/install).

* Clone that project from Github.
* Run `go mod download` command to install all mods.
* Install Goreleaser by running `go install github.com/goreleaser/goreleaser/v2@latest`
* Run `build.bash` if you are building from Linux.
* Run `build.bat` if you are building from Windows.
* Build will be generated in the `./dist` folder

## :page_with_curl: License

Aura is open-source software licensed under the [MIT License](LICENSE).
