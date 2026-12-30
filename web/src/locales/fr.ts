// French locale: English source string → French. Missing keys fall back to the
// English key, so partial coverage is safe. Keep keys in sync with the t("…")
// calls in the components.
export const fr: Record<string, string> = {
  "{text}: {detail}": "{text} : {detail}",
  running: "en cours",
  completed: "terminé",
  "waiting: {reason}": "en attente : {reason}",
  "failed: {reason} (exit code {code})": "échec : {reason} (code de sortie {code})",
  Language: "Langue",
  Invitation: "Invitation",
  "Confirm this email address": "Confirmer cette adresse e-mail",
  managed: "géré",
  external: "externe",
  // Generic / chrome
  "Admin role for {name}": "Rôle administrateur de {name}",
  Command: "Commande",
  "Database host": "Hôte de base de données",
  Protocol: "Protocole",
  "Action for task {number}": "Action de la tâche {number}",
  "Command for task {number}": "Commande de la tâche {number}",
  "Paths to keep": "Chemins à conserver",
  "Loading…": "Chargement…",
  Servers: "Serveurs",
  Admin: "Admin",
  Account: "Compte",
  Logout: "Déconnexion",
  Save: "Enregistrer",
  "Saving…": "Enregistrement…",
  Cancel: "Annuler",
  Delete: "Supprimer",
  Close: "Fermer",
  Refresh: "Actualiser",
  Create: "Créer",
  Name: "Nom",
  Username: "Nom d'utilisateur",
  Password: "Mot de passe",
  Email: "E-mail",
  Role: "Rôle",
  administrator: "administrateur",
  user: "utilisateur",
  "(admin)": "(admin)",
  "(scoped admin)": "(admin restreint)",

  // Auth
  "Sign in": "Se connecter",
  "Sign in to continue": "Connectez-vous pour continuer",
  "Create the admin account": "Créer le compte administrateur",
  "Create admin": "Créer l'admin",
  "Enter your authentication code": "Saisissez votre code d'authentification",
  "Too many sign-in attempts. Try again in a few minutes.":
    "Trop de tentatives de connexion. Réessayez dans quelques minutes.",
  "Authentication code": "Code d'authentification",
  "6-digit code or recovery code": "Code à 6 chiffres ou code de secours",
  "From your authenticator app, or a recovery code.": "Depuis votre application d'authentification, ou un code de secours.",
  Verify: "Vérifier",
  "Forgot password?": "Mot de passe oublié ?",
  "Email (optional, for password reset)": "E-mail (optionnel, pour réinitialiser le mot de passe)",
  "Back to sign in": "Retour à la connexion",
  "Send reset link": "Envoyer le lien de réinitialisation",
  "Reset your password": "Réinitialiser votre mot de passe",
  "Username or email": "Nom d'utilisateur ou e-mail",
  "If an account with that username or email exists and email is configured, a reset link is on its way.":
    "Si un compte avec ce nom d'utilisateur ou cet e-mail existe et que l'e-mail est configuré, un lien de réinitialisation est en route.",
  "New password": "Nouveau mot de passe",
  "Choose a new password": "Choisissez un nouveau mot de passe",
  "Confirm password": "Confirmer le mot de passe",
  "Reset password": "Réinitialiser le mot de passe",
  "Your password has been reset.": "Votre mot de passe a été réinitialisé.",
  "Password must be at least 8 characters.": "Le mot de passe doit faire au moins 8 caractères.",
  "Passwords don't match.": "Les mots de passe ne correspondent pas.",

  // Server list / create
  "No servers yet. Create one to get started.": "Aucun serveur pour l'instant. Créez-en un pour commencer.",
  "New server": "Nouveau serveur",
  "Create server": "Créer le serveur",
  "Creating…": "Création…",
  Desired: "Souhaité",
  Phase: "Phase",
  Status: "État",
  Cluster: "Cluster",
  Template: "Modèle",
  Image: "Image",
  Memory: "Mémoire",
  "Memory limit": "Limite mémoire",
  "e.g. 4Gi (optional)": "ex. 4Gi (optionnel)",
  "e.g. 4Gi": "ex. 4Gi",
  Storage: "Stockage",
  "Volume size": "Taille du volume",
  "Host path": "Chemin hôte",
  "Network exposure": "Exposition réseau",
  "There is no template yet. A server is made from a template, and templates are the Pterodactyl or Pelican eggs you import: most games have one in Pelican's repositories.":
    "Il n'y a encore aucun modèle. Un serveur se crée à partir d'un modèle, et les modèles sont les eggs Pterodactyl ou Pelican que vous importez : la plupart des jeux en ont un dans les dépôts de Pelican.",
  "Pelican's egg repositories": "Les dépôts d'eggs de Pelican",
  "There is no template yet: an administrator has to import one, a Pterodactyl or Pelican egg, before a server can be created.":
    "Il n'y a encore aucun modèle : un administrateur doit en importer un, un egg Pterodactyl ou Pelican, avant qu'un serveur puisse être créé.",
  "NodePort (node IP : allocated port)": "NodePort (IP du nœud : port attribué)",
  "LoadBalancer (external IP)": "LoadBalancer (IP externe)",
  "ClusterIP (in-cluster only)": "ClusterIP (dans le cluster seulement)",
  "Ports: {ports}": "Ports : {ports}",
  "Auto-sleep when idle (no players) after": "Mise en veille auto sans joueurs après",
  "Wake when a player connects (TCP; first attempt reconnects)":
    "Réveiller à la connexion d'un joueur (TCP ; le joueur se reconnecte une fois)",
  "Transparent proxy (TCP+UDP, no reconnect; required for UDP)":
    "Proxy transparent (TCP+UDP, sans reconnexion ; requis pour l'UDP)",
  "Without a limit the server may use all of its node's memory, and a Java server sizes itself from it.":
    "Sans limite, le serveur peut prendre toute la mémoire de son nœud, et un serveur Java se dimensionne d'après elle.",
  "The primary port is the one the game listens on: the egg hands it to the game as SERVER_PORT, so enter the game's usual port. The others come from the egg's variables.":
    "Le port principal est celui où le jeu écoute : l'egg le lui transmet en SERVER_PORT, indiquez donc le port habituel du jeu. Les autres viennent des variables de l'egg.",
  "game port": "port du jeu",
  Variables: "Variables",
  "Start immediately": "Démarrer immédiatement",

  // Power / states / phases
  Start: "Démarrer",
  "Starting…": "Démarrage…",
  Stop: "Arrêter",
  "Stopping…": "Arrêt…",
  Restart: "Redémarrer",
  "Restarting…": "Redémarrage…",
  Kill: "Tuer",
  "Killing…": "Arrêt forcé…",
  Wake: "Réveiller",
  Suspend: "Suspendre",
  Unsuspend: "Réactiver",
  "An administrator has suspended this server. You can look at it, but it cannot be started, changed or deleted until the suspension is lifted.":
    "Un administrateur a suspendu ce serveur. Vous pouvez le consulter, mais il ne peut être ni démarré, ni modifié, ni supprimé tant que la suspension n'est pas levée.",
  Back: "Retour",
  "Desired state": "État souhaité",
  Namespace: "Namespace",
  Running: "En marche",
  Stopped: "Arrêté",
  Suspended: "Suspendu",
  Installing: "Installation",
  Starting: "Démarrage",
  Stopping: "Arrêt",
  Crashed: "Planté",
  Error: "Erreur",
  Hibernated: "En hibernation",
  "Setup log": "Journal d'installation",
  "Load older": "Charger plus ancien",
  "Time zone": "Fuseau horaire",
  "Cancel transfer": "Annuler le transfert",
  "Cancelling…": "Annulation…",
  "Finalizing": "Finalisation",
  "Search servers": "Rechercher un serveur",
  "No server matches that search.": "Aucun serveur ne correspond à cette recherche.",
  "Two-factor authentication required": "Authentification à deux facteurs obligatoire",
  "This panel requires a second factor. Set one up to carry on — nothing else is available until you do.":
    "Ce panel exige un second facteur. Configurez-en un pour continuer — rien d'autre n'est accessible d'ici là.",
  "Two-factor policy": "Politique deux facteurs",
  "Accounts covered by this keep their session but reach only the enrolment page until they have a second factor, and their API keys are refused meanwhile.":
    "Les comptes concernés gardent leur session mais n'atteignent que la page d'inscription tant qu'ils n'ont pas de second facteur, et leurs clés API sont refusées d'ici là.",
  "Accounts it covers without a second factor: {accounts}. Until they add one, they reach only the enrolment page, and their API keys ({keys}) are refused.":
    "Comptes concernés sans second facteur : {accounts}. Tant qu'ils n'en ont pas ajouté un, ils n'atteignent que la page d'inscription, et leurs clés API ({keys}) sont refusées.",
  "Every account it covers already has a second factor.": "Tous les comptes concernés ont déjà un second facteur.",
  "This covers you, and your account has no second factor: enable one in Account first.":
    "Ce réglage vous concerne et votre compte n'a pas de second facteur : activez-en un d'abord dans Compte.",
  "Require a second factor?": "Exiger un second facteur ?",
  "Not required": "Non obligatoire",
  "Administrators only": "Administrateurs seulement",
  Everyone: "Tout le monde",
  "Only a superadmin can change this.": "Seul un superadmin peut modifier ce réglage.",
  "UTC (default)": "UTC (défaut)",
  "IANA name. Leave empty to use the control plane's zone, which is usually UTC.":
    "Nom IANA. Laissez vide pour le fuseau du control plane, en général UTC.",
  "That is the whole log.": "C'est tout le journal.",
  "Output of the install script and the config render. A server stuck on Installing, or in Error, explains itself here.":
    "Sortie du script d'installation et du rendu de configuration. Un serveur bloqué sur Installation, ou en Erreur, s'explique ici.",
  "This template has no install step.": "Ce template n'a pas d'étape d'installation.",
  "Last install, {date}": "Dernière installation, {date}",
  "This step produced no output.": "Cette étape n'a rien écrit.",
  "No output: {reason}": "Aucune sortie : {reason}",
  Hibernation: "Hibernation",
  Exposure: "Exposition",
  Message: "Message",
  "Its log ends with": "Son journal se termine par",
  Endpoints: "Points d'accès",

  // Transfer
  Transfer: "Transfert",
  "move to another cluster…": "déplacer vers un autre cluster…",
  "Transferring to {cluster} ({phase})… power and edits are paused until it finishes.":
    "Transfert vers {cluster} ({phase})… l'alimentation et les modifications sont en pause jusqu'à la fin.",

  // Account
  "Change password": "Changer le mot de passe",
  "Current password": "Mot de passe actuel",
  "Accept the Minecraft EULA to create this server.": "Acceptez le CLUF de Minecraft pour créer ce serveur.",
  "This server has no port to publish. Add one under Ports, or set the network exposure to cluster-internal.": "Ce serveur n’a aucun port à publier. Ajoutez-en un sous Ports, ou réglez l’exposition réseau sur interne au cluster.",
  "The address decides who can reset this account's password, so changing it asks for your password.": "L’adresse décide qui peut réinitialiser le mot de passe de ce compte : la changer demande donc votre mot de passe.",
  "Update password": "Mettre à jour le mot de passe",
  "Password changed.": "Mot de passe modifié.",
  "scoped admin ({perms})": "admin restreint ({perms})",

  // ---- Admin panels ----
  // Users
  Users: "Utilisateurs",
  User: "Utilisateur",
  "2FA": "2FA",
  "Quota (servers / mem MB / CPU cores / storage)": "Quota (serveurs / mém Mo / cœurs CPU / stockage)",
  superadmin: "superadmin",
  "scoped admin": "admin restreint",
  "admin: {role}": "admin : {role}",
  'Give "{name}" the admin role "{role}"?': "Donner à « {name} » le rôle admin « {role} » ?",
  'Take the admin role of "{name}" away?': "Retirer à « {name} » son rôle admin ?",
  'Make "{name}" a superadmin? They will control the whole panel: every server, every account, yours included.':
    "Faire de « {name} » un superadmin ? Ce compte contrôlera tout le panel : tous les serveurs et tous les comptes, le vôtre compris.",
  "Give up your own superadmin rights? Only another superadmin can give them back.":
    "Renoncer à vos propres droits de superadmin ? Seul un autre superadmin pourra vous les rendre.",
  'Take the superadmin rights of "{name}" away?': "Retirer à « {name} » ses droits de superadmin ?",
  "user (no admin)": "utilisateur (pas admin)",
  on: "on",
  off: "off",
  Demote: "Rétrograder",
  "Make admin": "Promouvoir admin",
  "Reset 2FA": "Réinitialiser la 2FA",
  "New user": "Nouvel utilisateur",
  "Create user": "Créer l'utilisateur",
  "Max servers": "Serveurs max",
  "Max memory MB": "Mémoire max Mo",
  "Max CPU cores": "Cœurs CPU max",
  "Max storage GiB": "Stockage max Gio",
  "0 servers: the account creates none until you change it. Empty: no limit. Servers created by users always need a memory limit, and a CPU limit once the account has a CPU quota.":
    "0 serveur : le compte n'en crée aucun tant que vous ne le changez pas. Vide : sans limite. Un serveur créé par un utilisateur demande toujours une limite mémoire.",
  Quotas: "Quotas",
  "Administrator (superadmin)": "Administrateur (superadmin)",
  'Delete user "{name}"? Their {count} server(s) are not deleted: they will be yours, {me}.':
    "Supprimer l'utilisateur « {name} » ? Ses {count} serveur(s) ne sont pas supprimés : ils vous reviennent, {me}.",
  'Delete user "{name}"?': "Supprimer l'utilisateur « {name} » ?",
  'Reset two-factor authentication for "{name}"? They will sign in with just their password until they re-enable it.':
    "Réinitialiser l'authentification à deux facteurs pour « {name} » ? Il se connectera avec seulement son mot de passe jusqu'à ce qu'il la réactive.",

  // Admin roles
  "Admin roles": "Rôles admin",
  "Bundles of admin permissions you can assign to users for scoped admin access.":
    "Ensembles de permissions admin attribuables aux utilisateurs pour un accès admin restreint.",
  "Assign roles in Users.": "Attribuez les rôles dans l’onglet Utilisateurs.",
  Permissions: "Permissions",
  "every server: its page, power, console, files, settings, suspension and deletion":
    "tous les serveurs : fiche, alimentation, console, fichiers, réglages, suspension et suppression",
  "user accounts and their quotas, not admin status; resetting a password gives access to that user's servers":
    "les comptes et leurs quotas, sans le statut d’administrateur ; réinitialiser un mot de passe donne accès aux serveurs du compte",
  "importing, editing and deleting templates (eggs)": "importer, modifier et supprimer des modèles (eggs)",
  "the registered clusters; registering one or replacing its kubeconfig is for superadmins":
    "les clusters enregistrés ; en ajouter un ou remplacer son kubeconfig est réservé aux superadmins",
  "Only a superadmin can register a cluster.": "Seul un superadmin peut enregistrer un cluster.",
  "database hosts; the image of a managed one is for superadmins to choose": "les hôtes de bases de données ; l’image d’un hôte géré est choisie par les superadmins",
  "the panel-wide notification channels": "les canaux de notification du panneau",
  "how many backups are kept and the network settings; the backup target and the email settings read-only, as changing them is for superadmins":
    "le nombre de sauvegardes conservées et les réglages réseau ; la cible des sauvegardes et les réglages e-mail en lecture seule, leur modification étant réservée aux superadmins",
  "the panel-wide activity log": "le journal d’activité du panneau",
  none: "aucune",
  Edit: "Modifier",
  "No roles yet.": "Aucun rôle pour l'instant.",
  "Edit role": "Modifier le rôle",
  "New role": "Nouveau rôle",
  Description: "Description",
  "Save role": "Enregistrer le rôle",
  "Create role": "Créer le rôle",
  'Delete role "{name}"?': "Supprimer le rôle « {name} » ?",

  // Network
  Network: "Réseau",
  "Public hostname shown to players in server endpoints and the SFTP connection, instead of the raw node IP. Point a DNS record at your node, then enter it here.":
    "Nom d'hôte public affiché aux joueurs dans les endpoints des serveurs et la connexion SFTP, au lieu de l'IP brute du nœud. Faites pointer un enregistrement DNS vers votre nœud, puis saisissez-le ici.",
  "Endpoint hostname (blank = use node IP)": "Nom d'hôte des endpoints (vide = utiliser l'IP du nœud)",
  "Detected node address:": "Adresse du nœud détectée :",
  "your DNS record should point here.": "votre enregistrement DNS doit pointer ici.",
  Hostname: "Nom d'hôte",
  "(panel default)": "(défaut du panneau)",
  "Endpoint hostname": "Nom d'hôte des endpoints",
  "Hostname published to players for servers on this cluster. Each cluster fronts its own nodes, so set it per cluster; leave it blank to use the panel-wide hostname from Network settings.":
    "Nom d'hôte publié aux joueurs pour les serveurs de ce cluster. Chaque cluster a ses propres nœuds : réglez-le par cluster ; laissez vide pour utiliser le nom d'hôte global des réglages Réseau.",
  "Saved. New endpoints use it on the next reconcile.":
    "Enregistré. Les nouveaux endpoints l'utilisent à la prochaine réconciliation.",

  // Email (SMTP)
  "Email (SMTP)": "E-mail (SMTP)",
  "Outbound email for self-service password reset.": "E-mail sortant pour la réinitialisation de mot de passe en self-service.",
  "Currently configured.": "Actuellement configuré.",
  "Not configured — password reset is disabled.": "Non configuré — la réinitialisation de mot de passe est désactivée.",
  "SMTP host (blank = disable)": "Hôte SMTP (vide = désactiver)",
  Port: "Port",
  "From address": "Adresse d'expéditeur",
  TLS: "TLS",
  "Implicit TLS": "TLS implicite",
  "(current)": "(actuel)",
  "It has no install step: the image does the work at start.": "Il n'a pas d'étape d'installation : l'image fait le travail au démarrage.",
  "Its install runs on the next start.": "Son installation s'exécute au prochain démarrage.",
  "Re-runs the template's install script, optionally on another template or image. Applied on the next reconcile, which restarts the server.": "Relance le script d'installation du modèle, éventuellement sur un autre modèle ou une autre image. Appliqué à la prochaine réconciliation, qui redémarre le serveur.",
  "Reinstall or change template": "Réinstaller ou changer de modèle",
  "Reset to the new template's defaults: {vars}.": "Remis aux valeurs par défaut du nouveau modèle : {vars}.",
  "Switch & wipe": "Changer et effacer",
  "Switch template": "Changer de modèle",
  "Switch this server to \"{name}\"? Ports, resources and — unless wiped — its files are kept. Variables with the same name carry over; the others take the new template's defaults.": "Passer ce serveur sur « {name} » ? Les ports, les ressources et — sauf effacement — ses fichiers sont conservés. Les variables de même nom sont reprises ; les autres prennent les valeurs par défaut du nouveau modèle.",
  "Switched to \"{name}\".": "Passé sur « {name} ».",
  "The new template's install script runs on the next start.": "Le script d'installation du nouveau modèle s'exécute au prochain démarrage.",
  "This template has no install step. Pick another template to switch to.": "Ce modèle n'a pas d'étape d'installation. Choisissez un autre modèle vers lequel basculer.",
  "leave blank to keep the current value, if any": "laisser vide pour garder la valeur actuelle, s'il y en a une",
  "required by the new template": "requis par le nouveau modèle",
  "failing — {n} event missed": "en échec — {n} événement manqué",
  "failing — {n} events missed in a row": "en échec — {n} événements manqués d'affilée",
  "last failure: {time}": "dernier échec : {time}",
  "last delivered {time}": "dernière livraison {time}",
  "None (cleartext)": "Aucun (en clair)",
  "Port 465 usually expects TLS from the first byte: choose implicit TLS.":
    "Le port 465 attend en général du TLS dès le premier octet : choisissez TLS implicite.",
  "Port {port} usually greets in plain text and offers STARTTLS: choose STARTTLS.":
    "Le port {port} répond en général en clair et propose STARTTLS : choisissez STARTTLS.",
  "Panel public URL (for reset links)": "URL publique du panneau (pour les liens de réinitialisation)",
  "The template's own (not shown)": "Celle du modèle (non affichée)",
  "•••••• (leave blank to keep)": "•••••• (laisser vide pour garder)",
  Saved: "Enregistré",
  "Saved.": "Enregistré.",
  "Test email sent.": "E-mail de test envoyé.",
  "test recipient (or your email)": "destinataire de test (ou votre e-mail)",
  "Send test email": "Envoyer un e-mail de test",

  // Activity log
  "Activity log": "Journal d'activité",
  "No activity yet.": "Aucune activité pour l'instant.",
  When: "Quand",
  Action: "Action",
  Server: "Serveur",
  Event: "Événement",
  system: "système",
  Detail: "Détail",
  "no limit": "sans limite",
  "not running": "à l'arrêt",
  "usage unavailable": "utilisation indisponible",

  // Eggs / templates
  "Eggs / templates": "Eggs / modèles",
  "The game/app templates available to servers. Import existing Pterodactyl/Pelican eggs, or edit and export your own.":
    "Les modèles de jeux/apps disponibles pour les serveurs. Importez des eggs Pterodactyl/Pelican existants, ou éditez et exportez les vôtres.",
  Slug: "Slug",
  Images: "Images",
  Vars: "Vars",
  Ver: "Ver",
  Export: "Exporter",
  "Edit {slug}": "Modifier {slug}",
  "Native template JSON. The slug is fixed. Changes make a new version: a server that is running keeps the one it started with until it restarts.":
    "JSON natif du modèle. Le slug est figé. Les changements créent une nouvelle version : un serveur en marche garde celle avec laquelle il a démarré jusqu'à son prochain redémarrage.",
  "Import an egg": "Importer un egg",
  "Paste a Pterodactyl/Pelican egg, or a template exported from another install. If a template already has its name, you choose whether to replace it or to add this one beside it.":
    "Collez un egg Pterodactyl/Pelican, ou un modèle exporté d'une autre installation. Si un modèle porte déjà son nom, vous choisissez de le remplacer ou d'ajouter celui-ci à côté.",
  'A template "{name}" ({slug}, version {version}) already exists, used by {servers} server(s).':
    "Un modèle « {name} » ({slug}, version {version}) existe déjà, utilisé par {servers} serveur(s).",
  "Replace it": "Le remplacer",
  "Import as a new template": "Importer comme nouveau modèle",
  "Import egg": "Importer l'egg",
  "Importing…": "Import…",
  Import: "Importer",
  "Import from URL": "Importer depuis une URL",
  "Point at the egg file; a GitHub/GitLab file page link is converted to the raw file automatically.":
    "Indiquez le fichier de l'egg ; un lien vers la page d'un fichier GitHub/GitLab est converti automatiquement vers le fichier brut.",
  "Fetch an egg straight from a URL, e.g. a file in github.com/pelican-eggs (Pterodactyl JSON and Pelican YAML are both read).":
    "Récupère un egg directement depuis une URL, p. ex. un fichier de github.com/pelican-eggs (le JSON Pterodactyl et le YAML Pelican sont lus tous les deux).",
  "Template saved.": "Modèle enregistré.",
  'Delete template "{name}"?': "Supprimer le modèle « {name} » ?",
  'Imported "{name}".': "Importé « {name} ».",

  // Clusters
  Clusters: "Clusters",
  "Deploy targets. The local cluster is the one the control plane runs in; add remote clusters by registering their kubeconfig (stored encrypted).":
    "Cibles de déploiement. Le cluster local est celui où tourne le control plane ; ajoutez des clusters distants en enregistrant leur kubeconfig (stocké chiffré).",
  Type: "Type",
  Nodes: "Nœuds",
  local: "local",
  remote: "distant",
  reachable: "joignable",
  unreachable: "injoignable",
  "This cluster does not apply NetworkPolicies: every server on it can reach the others and the cluster's network. Install a network plugin that applies them, then restart the controller.":
    "Ce cluster n'applique pas les NetworkPolicy : chaque serveur peut y joindre les autres et le réseau du cluster. Installez un plugin réseau qui les applique, puis redémarrez le contrôleur.",
  "not checked yet": "pas encore vérifié",
  Main: "Principal",
  "wakes an hour per address (0: no limit)": "réveils par heure et par adresse (0 : aucune limite)",
  "Limits per address": "Limites par adresse",
  "Wakes an hour per address (0: no limit)": "Réveils par heure et par adresse (0 : aucune limite)",
  "Stops one address from waking the server over and over. Leave 0 if players reach it through a Velocity or BungeeCord proxy, a NAT, or a cluster that hides their address: they would all share the count. TCP only: the address of a UDP packet can be forged.":
    "Empêche une même adresse de réveiller le serveur sans arrêt. Laissez 0 si les joueurs passent par un proxy Velocity ou BungeeCord, un NAT, ou un cluster qui masque leur adresse : ils se partageraient tous le compte. TCP seulement : l'adresse d'un paquet UDP peut être falsifiée.",
  "pass the player's address to the game (PROXY protocol)": "transmettre l'adresse du joueur au jeu (PROXY protocol)",
  "The game must be set to expect it, or it refuses every player: Paper's proxies.proxy-protocol, Velocity's haproxy-protocol, BungeeCord's proxy_protocol. It is sent on a Minecraft server's game port, and on every TCP port of other games, which only the proxy reaches then. Turn the game's setting off before the proxy or sleeping: players would reach the game themselves, and it would take any address they claim.":
    "Le jeu doit être réglé pour l'attendre, sinon il refuse tous les joueurs : proxies.proxy-protocol de Paper, haproxy-protocol de Velocity, proxy_protocol de BungeeCord. Il est envoyé sur le port de jeu d'un serveur Minecraft, et sur chaque port TCP des autres jeux, que seul le proxy atteint alors. Coupez le réglage du jeu avant le proxy ou la mise en veille : les joueurs atteindraient le jeu eux-mêmes, et il prendrait l'adresse qu'ils annoncent.",
  "The game sees every player with the proxy's address: its IP bans and per-address limits, such as Paper's connection throttle, apply to all players at once. Pass the player's address if the game can read it.":
    "Le jeu voit tous les joueurs avec l'adresse du proxy : ses bannissements par IP et ses limites par adresse, comme le connection-throttle de Paper, s'appliquent à tous les joueurs à la fois. Transmettez l'adresse du joueur si le jeu sait la lire.",
  "address not approved": "adresse non approuvée",
  "The panel and the servers reach this host at a private or in-cluster address only once a superadmin approves it.":
    "Le panneau et les serveurs n'atteignent cet hôte à une adresse privée ou interne au cluster qu'une fois qu'un superadmin l'a approuvée.",
  "servers reach it at": "les serveurs l'atteignent à",
  "Approve address": "Approuver l'adresse",
  'Let the panel, and the servers given a database there, reach {address}, even at a private or in-cluster address? Database host: "{name}"':
    "Permettre au panel, et aux serveurs qui y ont une base, d'atteindre {address}, même à une adresse privée ou interne au cluster ? Hôte de bases de données : « {name} »",
  Test: "Tester",
  Hide: "Masquer",
  Remove: "Supprimer",
  Ports: "Ports",
  primary: "principal",
  "Add port": "Ajouter un port",
  "Pick TCP / UDP for a port that needs both (e.g. a game port that also serves a UDP query).":
    "Choisissez TCP / UDP pour un port qui a besoin des deux (ex. un port de jeu qui sert aussi une requête UDP).",
  "Save ports": "Enregistrer les ports",
  "restarts the server": "redémarre le serveur",
  "Start requested — the server is spinning up.": "Démarrage demandé — le serveur monte.",
  "Stop requested — the server is shutting down gracefully.":
    "Arrêt demandé — le serveur s'éteint proprement.",
  "Restart requested — the game gets its stop command, and starts again once it is down.":
    "Redémarrage demandé — le jeu reçoit sa commande d'arrêt, puis redémarre une fois arrêté.",
  "Kill requested — forcing the pod to stop immediately.":
    "Arrêt forcé demandé — le pod est stoppé immédiatement.",
  "Transfer this server to {name}?\n\nIt will be stopped, its data backed up and restored on the destination, then the source removed. This can take a while.":
    "Transférer ce serveur vers {name} ?\n\nIl sera arrêté, ses données sauvegardées puis restaurées sur la destination, et la source supprimée. Cela peut prendre du temps.",
  "Delete this server? Its pod, service, config, data volume and every backup snapshot it owns are permanently removed. This cannot be undone.":
    "Supprimer ce serveur ? Son pod, son service, sa config, son volume de données et tous ses instantanés de sauvegarde sont supprimés définitivement. Action irréversible.",
  "Edit this server's configuration. A ↻ marker appears on a pending change that will restart the server.":
    "Modifiez la configuration de ce serveur. Un marqueur ↻ apparaît sur une modification non enregistrée qui redémarrera le serveur.",
  "Ports saved; the server restarts to apply.": "Ports enregistrés ; le serveur redémarre pour appliquer.",
  "The ports this server exposes; pick the primary (the port players connect to). Saving restarts the server.":
    "Les ports exposés par ce serveur ; choisissez le principal (celui auquel les joueurs se connectent). L'enregistrement redémarre le serveur.",
  "Search or select a template…": "Rechercher ou choisir un modèle…",
  "No templates match your search.": "Aucun modèle ne correspond à votre recherche.",
  "This template declares no ports; define them here and pick the primary (the port players connect to).":
    "Ce modèle ne déclare aucun port ; définissez-les ici et choisissez le principal (celui auquel les joueurs se connectent).",
  Node: "Nœud",
  Ready: "Prêt",
  Version: "Version",
  CPU: "CPU",
  cores: "cœurs",
  IP: "IP",
  "No nodes (or not listable).": "Aucun nœud (ou non listable).",
  "Register a remote cluster": "Enregistrer un cluster distant",
  "Kubeconfig (YAML)": "Kubeconfig (YAML)",
  "Registering…": "Enregistrement…",
  "Register cluster": "Enregistrer le cluster",
  'Remove cluster "{name}"? Servers on it must be deleted first.':
    "Retirer le cluster « {name} » ? Les serveurs dessus doivent d'abord être supprimés.",

  // Database hosts
  "Database hosts": "Hôtes de bases de données",
  "MySQL/MariaDB servers the panel provisions databases on. Register an external server, or have Quetzal deploy and manage a MariaDB in-cluster.":
    "Serveurs MySQL/MariaDB sur lesquels le panel provisionne des bases. Enregistrez un serveur externe, ou laissez Quetzal déployer et gérer une MariaDB dans le cluster.",
  Kind: "Type",
  Address: "Adresse",
  DBs: "BDD",
  unknown: "inconnu",
  "Add a host": "Ajouter un hôte",
  "External (existing server)": "Externe (serveur existant)",
  "Managed (Quetzal deploys MariaDB)": "Géré (Quetzal déploie MariaDB)",
  Host: "Hôte",
  "Admin user": "Utilisateur admin",
  "Admin password": "Mot de passe admin",
  "Required, certificate verified": "Obligatoire, certificat vérifié",
  "Required, any certificate (unsafe)": "Obligatoire, tout certificat accepté (risqué)",
  "Off, passwords sent in plaintext (unsafe)": "Désactivé, mots de passe envoyés en clair (risqué)",
  "CA certificate, PEM (optional)": "Certificat de l'AC, PEM (optionnel)",
  "The panel logs in to this server as its administrator and sends it every database password it sets. Without a verified certificate, anyone on the network between them can read those or take over the session. Give the CA that signed the server's certificate if it is not publicly trusted.":
    "Le panel se connecte à ce serveur en tant qu'administrateur et lui envoie chaque mot de passe de base qu'il définit. Sans certificat vérifié, n'importe qui sur le réseau entre les deux peut les lire ou détourner la session. Indiquez l'AC qui a signé le certificat du serveur s'il n'est pas reconnu publiquement.",
  "Advertised host (optional)": "Hôte annoncé (optionnel)",
  "defaults to host": "par défaut = hôte",
  "Advertised port (optional)": "Port annoncé (optionnel)",
  "Quetzal deploys a MariaDB (Deployment + PVC + Service) on the local cluster and owns the root password. Game servers reach it via the in-cluster DNS name.":
    "Quetzal déploie une MariaDB (Deployment + PVC + Service) sur le cluster local et possède le mot de passe root. Les serveurs de jeu l'atteignent via le nom DNS interne.",
  "Storage size": "Taille du stockage",
  "Namespace (optional)": "Namespace (optionnel)",
  "Max databases (0 = ∞)": "Bases max (0 = ∞)",
  "Add host": "Ajouter l'hôte",
  "Adding…": "Ajout…",

  // Notifications
  Notifications: "Notifications",
  "Global channels receive every event (panel and all servers).": "Les canaux globaux reçoivent tous les événements (panneau et tous les serveurs).",
  "Channels here receive only this server's events.": "Les canaux ici ne reçoivent que les événements de ce serveur.",
  "No channels yet.": "Aucun canal pour l'instant.",
  Events: "Événements",
  all: "tous",
  enabled: "activé",
  disabled: "désactivé",
  Disable: "Désactiver",
  Enable: "Activer",
  Enabled: "Activé",
  "New channel": "Nouveau canal",
  'Edit "{name}"': "Modifier « {name} »",
  "Events (none selected = all, except schedule runs and changes to channels)":
    "Événements (aucun sélectionné = tous, sauf les exécutions de tâches planifiées et les modifications de canaux)",
  "Add channel": "Ajouter un canal",
  "Save changes": "Enregistrer les modifications",
  " (configured — leave blank to keep)": " (configuré — laisser vide pour garder)",
  'Delete notification channel "{name}"?': "Supprimer le canal de notification « {name} » ?",
  'Delete database host "{name}"?': "Supprimer l'hôte de base de données « {name} » ?",

  // Notification field labels (FIELDS)
  "Webhook URL": "URL du webhook",
  URL: "URL",
  "Signing secret (optional)": "Secret de signature (optionnel)",
  "SMTP host": "Hôte SMTP",
  "SMTP host (blank: the panel's email settings)": "Hôte SMTP (vide : celui des réglages e-mail du panneau)",
  "From address (blank: the panel's)": "Adresse d'expéditeur (vide : celle du panneau)",
  "To (comma-separated)": "Destinataires (séparés par des virgules)",
  "Through the panel's mail server, a server's channel writes only to the addresses of the server's owner and subusers, from the panel's address. To write to anyone else, give it an SMTP server of its own.":
    "Par le serveur de mail du panneau, un canal de serveur n'écrit qu'aux adresses du propriétaire et des sous-utilisateurs du serveur, depuis l'adresse du panneau. Pour écrire à quelqu'un d'autre, donnez-lui un serveur SMTP à lui.",
  "Username (optional)": "Nom d'utilisateur (optionnel)",
  "Password (optional)": "Mot de passe (optionnel)",

  // ---- Server sub-panels ----
  // Files
  Files: "Fichiers",
  root: "racine",
  "New folder": "Nouveau dossier",
  Upload: "Téléverser",
  "Upload archive": "Téléverser une archive",
  "Download folder": "Télécharger le dossier",
  Download: "Télécharger",
  Rename: "Renommer",
  Size: "Taille",
  "Empty directory.": "Dossier vide.",
  "Server is stopped — files are served by a temporary maintenance pod. The first action may take a few seconds while it starts.":
    "Le serveur est arrêté — les fichiers sont servis par un pod de maintenance temporaire. La première action peut prendre quelques secondes le temps qu'il démarre.",
  Editing: "Édition de",
  "New folder name:": "Nom du nouveau dossier :",
  'Rename "{name}" to:': "Renommer « {name} » en :",
  'Delete "{name}"?': "Supprimer « {name} » ?",
  'Delete "{name}" and everything inside it?': "Supprimer « {name} » et tout son contenu ?",
  'Extract "{file}" into /{path}? Existing files with the same names are overwritten.':
    "Extraire « {file} » dans /{path} ? Les fichiers de même nom seront écrasés.",

  // Schedules
  "Scheduled tasks": "Tâches planifiées",
  "keeps its last {n} backups": "garde ses {n} dernières sauvegardes",
  "Backups of this schedule to keep": "Sauvegardes de cette planification à garder",
  "The panel's retention": "La rétention du panneau",
  "They are then counted apart from the server's other backups, e.g. 12 for a monthly one. Those of a deleted schedule stay until you delete them.": "Elles sont alors comptées à part des autres sauvegardes du serveur, par exemple 12 pour une sauvegarde mensuelle. Celles d’une planification supprimée restent jusqu’à ce que vous les supprimiez.",
  "only an administrator can give a schedule its own backup retention": "Seul un administrateur peut donner à une planification sa propre rétention de sauvegardes.",
  "No schedules yet.": "Aucune tâche planifiée pour l'instant.",
  Cron: "Cron",
  Tasks: "Tâches",
  "Next run": "Prochaine exécution",
  Last: "Dernière",
  never: "jamais",
  "Cron (5 fields)": "Cron (5 champs)",
  "nightly restart": "redémarrage nocturne",
  "Tasks (run in order)": "Tâches (exécutées dans l'ordre)",
  "say restarting soon": "say redémarrage imminent",
  "Seconds to wait after the previous task": "Secondes à attendre après la tâche précédente",
  wait: "attendre",
  "Keep going even if this task fails": "Continuer même si cette tâche échoue",
  "continue on fail": "continuer si échec",
  "Add task": "Ajouter une tâche",
  "A backup step ends when its backup does, so the next step runs after it. To copy a Minecraft world without stopping the server, send save-off and save-all flush before the backup and save-on after it, with \"continue on fail\" ticked on the backup so that saving always resumes.":
    "Une étape de sauvegarde se termine avec sa sauvegarde : l’étape suivante vient après. Pour copier un monde Minecraft sans arrêter le serveur, envoyez save-off et save-all flush avant la sauvegarde et save-on après, en cochant « continuer si échec » sur la sauvegarde pour que l’enregistrement reprenne toujours.",
  "Add schedule": "Ajouter la planification",
  'Delete schedule "{name}"?': "Supprimer la planification « {name} » ?",

  // Backups
  Backups: "Sauvegardes",
  "Backup target": "Cible de sauvegarde",
  "Hide target": "Masquer la cible",
  "Backup now": "Sauvegarder maintenant",
  "Queuing…": "Mise en file…",
  "No backup target configured yet — set one below to enable backups.":
    "Aucune cible de sauvegarde configurée — définissez-en une ci-dessous pour activer les sauvegardes.",
  "No backups yet.": "Aucune sauvegarde pour l'instant.",
  Restore: "Restaurer",
  "Restore backup #{id}?": "Restaurer la sauvegarde n° {id} ?",
  "Current data will be overwritten by the snapshot. The server must be stopped first (a live restore would corrupt the data), and cannot be started again until the restore has finished or been cancelled.":
    "Les données actuelles seront remplacées par l'instantané. Le serveur doit d'abord être arrêté (une restauration à chaud corromprait les données), et il ne pourra pas redémarrer avant la fin ou l'annulation de la restauration.",
  "Also restore its databases ({names}): each is emptied, then loaded from the backup.":
    "Restaurer aussi ses bases de données ({names}) : chacune est vidée, puis rechargée depuis la sauvegarde.",
  "Its databases are left as they are: restoring them takes the databases permission.":
    "Ses bases de données restent telles quelles : les restaurer demande la permission bases de données.",
  "Reply-To (optional)": "Adresse de réponse (facultatif)",
  "Where an answer goes. Mail from an address that answers nothing is read as less legitimate, by people and by spam filters.":
    "Où arrive une réponse. Un courrier venant d'une adresse qui ne répond à rien est jugé moins légitime, par les humains comme par les filtres anti-spam.",
  "+ {n} database": "+ {n} base de données",
  "+ {n} databases": "+ {n} bases de données",
  "+ databases loaded back: {names}": "+ bases rechargées : {names}",
  "Paths listed in .quetzalignore, at the root of the server's files, are left out of its backups (one pattern per line, as in a .gitignore). A restore leaves them as they are.":
    "Les chemins listés dans .quetzalignore, à la racine des fichiers du serveur, ne sont pas sauvegardés (un motif par ligne, comme dans un .gitignore). Une restauration les laisse tels quels.",
  "without the paths of .quetzalignore": "sans les chemins de .quetzalignore",
  "This backup left out the paths of .quetzalignore: they stay as they are on the server.":
    "Cette sauvegarde n'a pas copié les chemins de .quetzalignore : ils restent tels quels sur le serveur.",
  "Delete this backup? Its snapshot is removed from the repository and the data cannot be recovered.":
    "Supprimer cette sauvegarde ? Son snapshot est retiré du dépôt et les données seront irrécupérables.",
  "Delete this record?": "Supprimer cet enregistrement ?",
  "Deleting…": "Suppression…",
  "Wait for this operation to finish.": "Attendez la fin de cette opération.",
  "Cancel this operation? It has not started yet.": "Annuler cette opération ? Elle n'a pas encore commencé.",
  "This page could not be shown": "Cette page n'a pas pu s'afficher",
  "Something on it failed to render. The rest of the panel still works; a bug report with the error below helps.":
    "Un élément de la page n'a pas pu s'afficher. Le reste du panneau fonctionne ; un rapport de bug avec l'erreur ci-dessous aide.",
  "Back to the servers": "Retour aux serveurs",
  "Setup code": "Code d'installation",
  Security: "Sécurité",
  Administration: "Administration",
  "The panel prints it in its log:": "Le panneau l'écrit dans son journal :",
  "You were not given this server's console.": "La console de ce serveur ne vous a pas été confiée.",
  "If you replace it, a server that is running keeps the version it started with until it restarts.":
    "Si vous le remplacez, un serveur en marche garde la version avec laquelle il a démarré jusqu'à son prochain redémarrage.",
  "S3 endpoint (host:port)": "Endpoint S3 (hôte:port)",
  Bucket: "Bucket",
  "Prefix (optional)": "Préfixe (optionnel)",
  "Region (optional)": "Région (optionnel)",
  "Keep last (snapshots)": "Conserver les derniers (snapshots)",
  "Runner image (optional, restic 0.17 or later)": "Image du runner (facultative, restic 0.17 ou plus récent)",
  "Use TLS (https)": "Utiliser TLS (https)",
  "Access key": "Clé d'accès",
  "Secret key": "Clé secrète",
  "(set — leave blank to keep)": "(défini — laisser vide pour garder)",
  "Repository password": "Mot de passe du dépôt",
  "(restic encryption key)": "(clé de chiffrement restic)",
  "Made to a previous backup target: it can't be restored from the current one.":
    "Faite vers une ancienne cible de sauvegarde : elle ne peut pas être restaurée depuis la cible actuelle.",
  "Saved without being checked: the panel could not reach the object store. If the backup jobs cannot reach it either, the first backup will fail.":
    "Enregistrée sans vérification : le panel n'a pas pu joindre le stockage objet. Si les tâches de sauvegarde ne le peuvent pas non plus, la première sauvegarde échouera.",
  "Backup target saved.": "Cible de sauvegarde enregistrée.",
  "Save target": "Enregistrer la cible",
  Succeeded: "Réussi",
  Failed: "Échoué",
  Pending: "En attente",
  Deleting: "Suppression",

  // Databases
  Databases: "Bases de données",
  "No databases yet.": "Aucune base de données pour l'instant.",
  Database: "Base de données",
  Endpoint: "Point d'accès",
  "Show password": "Afficher le mot de passe",
  "Rotate password": "Changer le mot de passe",
  "Create database": "Créer la base de données",
  "No database hosts are configured. Ask an admin to add one.":
    "Aucun hôte de base de données n'est configuré. Demandez à un admin d'en ajouter un.",
  " — full": " — plein",
  'Rotate the password for "{name}"? Anything using the old password will stop working.':
    "Changer le mot de passe de « {name} » ? Tout ce qui utilise l'ancien cessera de fonctionner.",
  'Delete database "{name}"? This drops the database and its data.':
    "Supprimer la base « {name} » ? Cela supprime la base et ses données.",

  // Console
  Console: "Console",
  Actions: "Actions",
  "Actions for {name}": "Actions pour {name}",
  Schedules: "Tâches",
  Access: "Accès",
  Settings: "Réglages",
  Deployment: "Déploiement",
  "Server sections": "Sections du serveur",
  "Delete this server": "Supprimer ce serveur",
  "Its data volume and every backup snapshot it owns go with it. This cannot be undone.":
    "Son volume de données et toutes ses sauvegardes disparaissent avec lui. C'est irréversible.",
  connected: "connecté",
  disconnected: "déconnecté",
  "— disconnected —": "— déconnecté —",
  "type a command and press Enter…": "tapez une commande et appuyez sur Entrée…",
  Send: "Envoyer",

  // Server settings
  "Startup & resources": "Démarrage & ressources",
  "Changes apply on the next reconcile, which restarts the server.":
    "Les changements s'appliquent à la prochaine réconciliation, qui redémarre le serveur.",
  Reinstall: "Réinstaller",
  "The server's files": "Les fichiers du serveur",
  "Keep them all: the install runs over them": "Tout garder : l'installation passe par-dessus",
  "Delete them all except the paths below — to update a modpack":
    "Tout supprimer sauf les chemins ci-dessous — pour mettre à jour un modpack",
  "The new version goes in clean: what the old one shipped and the new one does not — mods, configs, scripts — is gone, and the world stays. One path per line, from the server's files; * matches any name. The list is remembered for next time. A backup first is wise.":
    "La nouvelle version s'installe proprement : ce que l'ancienne apportait et que la nouvelle n'a plus — mods, configs, scripts — disparaît, et le monde reste. Un chemin par ligne, depuis les fichiers du serveur ; * remplace n'importe quel nom. La liste est retenue pour la prochaine fois. Mieux vaut faire une sauvegarde avant.",
  "List at least one path to keep, or delete all the files.":
    "Indiquez au moins un chemin à garder, ou supprimez tous les fichiers.",
  "Kept:": "Gardés :",
  "Kept in part, for the paths listed inside:": "Gardés en partie, pour les chemins listés dedans :",
  "Deleted:": "Supprimés :",
  "Nothing matches, so nothing is kept for:": "Rien ne correspond, donc rien n'est gardé pour :",
  "Delete them all": "Tout supprimer",
  "Delete all of this server's files except the path kept, then re-run the install script? What is deleted cannot be recovered without a backup.":
    "Supprimer tous les fichiers de ce serveur sauf le chemin gardé, puis relancer le script d'installation ? Ce qui est supprimé ne se récupère qu'avec une sauvegarde.",
  "Delete all of this server's files except the {n} paths kept, then re-run the install script? What is deleted cannot be recovered without a backup.":
    "Supprimer tous les fichiers de ce serveur sauf les {n} chemins gardés, puis relancer le script d'installation ? Ce qui est supprimé ne se récupère qu'avec une sauvegarde.",
  "Clean reinstall triggered — on the next start everything but the kept paths is deleted, then the install script runs.":
    "Réinstallation propre déclenchée — au prochain démarrage, tout sauf les chemins gardés est supprimé, puis le script d'installation s'exécute.",
  "Clean reinstall": "Réinstaller proprement",
  "Switch & clean reinstall": "Changer & réinstaller proprement",
  "Reinstall & wipe": "Réinstaller & effacer",
  "Reinstall AND WIPE all data? This permanently deletes the server's files, then re-runs the install script.":
    "Réinstaller ET EFFACER toutes les données ? Cela supprime définitivement les fichiers du serveur, puis relance le script d'installation.",
  "Reinstall this server? It re-runs the install script and restarts the server (data is kept).":
    "Réinstaller ce serveur ? Cela relance le script d'installation et redémarre le serveur (les données sont conservées).",
  "Reinstall triggered — the server will re-run its install script on the next start/reconcile.":
    "Réinstallation déclenchée — le serveur relancera son script d'installation au prochain démarrage/réconciliation.",
  "Variables saved.": "Variables enregistrées.",
  "Save variables": "Enregistrer les variables",
  "Resource limits": "Limites de ressources",
  "Memory (blank = unlimited)": "Mémoire (vide = illimité)",
  "CPU (blank = unlimited)": "CPU (vide = illimité)",
  "Resources saved.": "Ressources enregistrées.",
  "Save resources": "Enregistrer les ressources",
  "Image saved.": "Image enregistrée.",
  "Save image": "Enregistrer l'image",
  "Startup command": "Commande de démarrage",
  custom: "personnalisée",
  "Empty: the image's own entrypoint starts the server.": "Vide : le point d'entrée de l'image démarre le serveur.",
  "This server has a startup command of its own, set by an administrator: it no longer follows its template's.":
    "Ce serveur a sa propre commande de démarrage, définie par un administrateur : il ne suit plus celle de son modèle.",
  "The template's startup command.": "La commande de démarrage du modèle.",
  "{{VARIABLE}} placeholders are filled in with the server's variables.": "Les {{VARIABLE}} y sont remplacées par les variables du serveur.",
  "The template's command": "La commande du modèle",
  "Startup command saved.": "Commande de démarrage enregistrée.",
  "The server runs its template's startup command again.": "Le serveur reprend la commande de démarrage de son modèle.",
  "Save startup command": "Enregistrer la commande",
  "New file": "Nouveau fichier",
  "New file name:": "Nom du nouveau fichier :",
  "\"{name}\" already exists.": "« {name} » existe déjà.",
  "port {port}": "port {port}",
  "Import SQL…": "Importer du SQL…",
  "Cancel the import": "Annuler l'import",
  "Last import": "Dernier import",
  "Empty the database first": "Vider la base d'abord",
  "SQL file, from the server's files": "Fichier SQL, parmi les fichiers du serveur",
  "Upload it first with the file manager or SFTP: a dump of one database (mysqldump, mariadb-dump), plain or gzipped. Lines that switch to another database and the definers of a dump made as root are left out, so a dump taken elsewhere fits.":
    "Envoyez-le d'abord avec le gestionnaire de fichiers ou en SFTP : le dump d'une base (mysqldump, mariadb-dump), brut ou compressé en gzip. Les lignes qui changent de base et les définisseurs d'un dump fait en root sont ignorés, pour qu'un dump pris ailleurs convienne.",
  "The server has to be stopped: the import waits for it, and the server cannot be started until the import is done.":
    "Le serveur doit être arrêté : l'import l'attend, et le serveur ne peut pas redémarrer avant la fin de l'import.",
  "Waiting for the server to be stopped. It cannot be started until the import is done.":
    "En attente de l'arrêt du serveur. Il ne peut pas démarrer avant la fin de l'import.",
  "Load {path} into \"{name}\"? The database is emptied first: everything it holds now is replaced by the file.":
    "Charger {path} dans « {name} » ? La base est vidée d'abord : tout ce qu'elle contient est remplacé par le fichier.",
  "Load {path} into \"{name}\", on top of what it holds?": "Charger {path} dans « {name} », par-dessus ce qu'elle contient ?",
  "A server's backups take its databases with its files: each backup holds a dump of them.":
    "Les sauvegardes d'un serveur emportent ses bases de données avec ses fichiers : chaque sauvegarde en contient un dump.",
  "Use the template's": "Reprendre celle du modèle",
  "Its own startup command was dropped: it runs the new template's.": "Sa propre commande de démarrage a été retirée : il prend celle du nouveau modèle.",
  current: "actuelle",

  // Access (subusers)
  Subusers: "Sous-utilisateurs",
  "No subusers. Grant another account scoped access below.":
    "Aucun sous-utilisateur. Accordez un accès restreint à un autre compte ci-dessous.",
  Revoke: "Révoquer",
  "existing account": "compte existant",
  "Grant access": "Accorder l'accès",
  "Granting…": "Attribution…",
  "They could read the passwords of the server's databases, which stay valid: change them from the Databases tab.": "Cette personne pouvait lire les mots de passe des bases de données du serveur, qui restent valables : changez-les depuis l’onglet Bases de données.",
  "Revoke {name}'s access?": "Révoquer l'accès de {name} ?",

  // ---- Account (2FA / Email / SSH keys / API keys) ----
  "Two-factor authentication": "Authentification à deux facteurs",
  "Save your recovery codes now — they are shown only once.": "Enregistrez vos codes de secours maintenant — ils ne sont affichés qu'une fois.",
  "Each code works once if you lose your authenticator.": "Chaque code fonctionne une fois si vous perdez votre authentificateur.",
  "I've saved them": "Je les ai enregistrés",
  "2FA is enabled on your account.": "La 2FA est activée sur votre compte.",
  "Disable 2FA": "Désactiver la 2FA",
  "Confirm with a current code (or a recovery code) to disable.": "Confirmez avec un code actuel (ou un code de secours) pour désactiver.",
  Code: "Code",
  "Confirm disable": "Confirmer la désactivation",
  "Protect your account with a time-based one-time password (TOTP).": "Protégez votre compte avec un mot de passe à usage unique temporel (TOTP).",
  "Enable 2FA": "Activer la 2FA",
  "Scan this QR code with your authenticator app, or enter the setup key by hand, then type the code it shows to confirm.": "Scannez ce QR code avec votre application d'authentification, ou saisissez la clé de configuration à la main, puis tapez le code qu'elle affiche pour confirmer.",
  "QR code that adds this account to an authenticator app": "QR code qui ajoute ce compte à une application d'authentification",
  "Setup key (manual entry)": "Clé de configuration (saisie manuelle)",
  "otpauth URI (to paste)": "URI otpauth (à coller)",
  "Verification code": "Code de vérification",
  "Confirm & enable": "Confirmer & activer",
  "Used for self-service password reset. Optional.": "Sert à réinitialiser votre mot de passe vous-même. Facultatif.",
  "Current address": "Adresse actuelle",
  "confirmed": "confirmée",
  "not confirmed": "non confirmée",
  "Waiting for confirmation: {address}. Open the link we mailed to it.": "En attente de confirmation : {address}. Ouvrez le lien que nous y avons envoyé.",
  "Send the link again": "Renvoyer le lien",
  "Cancel the change": "Annuler le changement",
  "Link sent again.": "Lien renvoyé.",
  "Change cancelled.": "Changement annulé.",
  "Confirm this address": "Confirmer cette adresse",
  "We sent a link to {address}.": "Nous avons envoyé un lien à {address}.",
  "We sent a link to {address}. Your address changes once you open it.": "Nous avons envoyé un lien à {address}. Votre adresse changera quand vous l'ouvrirez.",
  "{address} is now your account's email address.": "{address} est désormais l'adresse e-mail de votre compte.",
  "Confirming your email address…": "Confirmation de votre adresse e-mail…",
  "Continue": "Continuer",
  "Email address": "Adresse e-mail",
  "Save email": "Enregistrer l'e-mail",
  "Email saved.": "E-mail enregistré.",
  "SSH keys": "Clés SSH",
  "Public keys authorized for SFTP access to servers you can manage files on.": "Clés publiques autorisées pour l'accès SFTP aux serveurs dont vous gérez les fichiers.",
  "Key added. SFTP accepts it within a minute or two, on the servers whose files you can manage.":
    "Clé ajoutée. SFTP l’accepte d’ici une à deux minutes, sur les serveurs dont vous pouvez gérer les fichiers.",
  "Key deleted. SFTP refuses it within a minute or two, and closes the sessions opened with it.":
    "Clé supprimée. SFTP la refuse d’ici une à deux minutes, et ferme les sessions ouvertes avec elle.",
  "No SSH keys.": "Aucune clé SSH.",
  Fingerprint: "Empreinte",
  "Add a key": "Ajouter une clé",
  "Name (optional)": "Nom (optionnel)",
  laptop: "portable",
  "Public key": "Clé publique",
  "Add key": "Ajouter la clé",
  'Delete SSH key "{name}"?': "Supprimer la clé SSH « {name} » ?",
  "its page: state, address, usage, backups, schedules and activity":
    "sa fiche : état, adresse, utilisation, sauvegardes, tâches planifiées et activité",
  "start, stop, restart and kill it": "le démarrer, l'arrêter, le redémarrer et le tuer",
  "its live console and setup log, commands included": "sa console en direct et son journal d'installation, commandes comprises",
  "its scheduled tasks, within the other permissions": "ses tâches planifiées, dans la limite des autres permissions",
  "take, restore and delete backups": "faire, restaurer et supprimer des sauvegardes",
  "its files, from the panel and over SFTP": "ses fichiers, depuis le panneau et en SFTP",
  "its variables, resources, ports, exposure, hibernation, reinstall":
    "ses variables, ressources, ports, exposition, hibernation, réinstallation",
  "its databases and their passwords": "ses bases de données et leurs mots de passe",
  "delete it": "le supprimer",
  'This key is already on your account, as "{name}".': "Cette clé est déjà sur votre compte, sous le nom « {name} ».",
  "API keys": "Clés d'API",
  "Use as a bearer token:": "À utiliser comme jeton bearer :",
  "A key inherits your permissions.": "Une clé hérite de vos permissions.",
  "It signs in without two-factor authentication: keep it as safe as your password and your second factor together.":
    "Elle se connecte sans double authentification : gardez-la aussi précieusement que votre mot de passe et votre second facteur réunis.",
  "New token (shown once — copy it now):": "Nouveau jeton (affiché une fois — copiez-le maintenant) :",
  "No API keys.": "Aucune clé d'API.",
  Prefix: "Préfixe",
  "Last used": "Dernière utilisation",
  "key name (e.g. ci)": "nom de la clé (ex. ci)",
  "Create key": "Créer la clé",
  'Revoke API key "{name}"?': "Révoquer la clé d'API « {name} » ?",

  // ---- ServerDetail (stats / hibernation / SFTP / activity) ----
  Resources: "Ressources",
  Disk: "Disque",
  "Net in": "Réseau entrant",
  "Net out": "Réseau sortant",
  Connect: "Connexion",
  Activity: "Activité",
  "auto-sleep when idle after": "mise en veille auto si inactif après",
  min: "min",
  "wake when a player connects (TCP)": "réveiller à la connexion d'un joueur (TCP)",
  "transparent proxy (TCP+UDP, no reconnect)": "proxy transparent (TCP+UDP, pas de reconnexion)",
  "connections allowed per address": "connexions autorisées par adresse",
  "Connections allowed per address": "Connexions autorisées par adresse",
  "Players behind a Velocity or BungeeCord proxy, a NAT or a DDoS filter all reach the server from one address, so leave this high. Lower it to stop one address from taking every connection the proxy can hold ({max}).": "Les joueurs derrière un proxy Velocity ou BungeeCord, un NAT ou un filtre anti-DDoS arrivent tous de la même adresse : laissez cette valeur haute. Baissez-la pour empêcher une seule adresse de prendre toutes les connexions que le proxy peut tenir ({max}).",
  "UDP servers need the transparent proxy to auto-sleep.": "Les serveurs UDP nécessitent le proxy transparent pour la mise en veille auto.",
  "Access this server's files over SFTP using an SSH key from your Account → SSH keys, whether the server is running or not.":
    "Accédez aux fichiers de ce serveur en SFTP avec une clé SSH de votre Compte → Clés SSH, que le serveur tourne ou non.",
  "Enable SFTP": "Activer le SFTP",
  "provisioning…": "provisionnement…",

  // Storage class picker, EULA checkbox and the settings hints, which arrived
  // after the last translation pass.
  " (default)": " (par défaut)",
  "(cluster default)": "(par défaut du cluster)",
  "Default storage class": "Classe de stockage par défaut",
  "Storage class": "Classe de stockage",
  "No storage classes found on this cluster.": "Aucune classe de stockage trouvée sur ce cluster.",
  "New servers on this cluster use this storageClass for their data volume. Leave it as the cluster default unless you have a reason to pin one.":
    "Les nouveaux serveurs de ce cluster utiliseront cette storageClass pour leur volume de données. Laissez la valeur par défaut du cluster sauf raison particulière d'en imposer une.",
  "I accept the": "J'accepte le",
  "Minecraft EULA": "CLUF de Minecraft",
  "Required for the server to start; applied on the next reconcile.":
    "Requis pour que le serveur démarre ; appliqué à la prochaine réconciliation.",
  "The ports this server exposes; pick the primary (the port players connect to).":
    "Les ports exposés par ce serveur ; désignez le principal (celui auquel les joueurs se connectent).",
  "Must start with \"quetzal-db-\". Quetzal creates this namespace and deletes it with the host, so it will not take over one it did not create. Leave blank to name it after the host.":
    "Doit commencer par « quetzal-db- ». Quetzal crée ce namespace et le supprime avec l’hôte : il ne reprendra donc pas un namespace qu’il n’a pas créé. Laissez vide pour le nommer d’après l’hôte.",

  // Préparation d'un cluster distant.
  "1. Apply on the remote cluster": "1. À appliquer sur le cluster distant",
  "2. Print the kubeconfig": "2. Afficher le kubeconfig",
  "Prepare the remote cluster first (recommended)":
    "Préparer d’abord le cluster distant (recommandé)",
  "An admin kubeconfig would give Quetzal — and anyone who reaches it — everything on that cluster. Run this there instead: it creates a service account with only the access Quetzal needs, then prints the kubeconfig to paste below.":
    "Un kubeconfig admin donnerait à Quetzal — et à quiconque l’atteint — tous les droits sur ce cluster. Exécutez plutôt ceci là-bas : cela crée un compte de service limité à ce dont Quetzal a besoin, puis affiche le kubeconfig à coller ci-dessous.",
  "The script takes the cluster's address from your kubectl context. If that is an address only your machine reaches (127.0.0.1, a tunnel, a port-forward), replace it in the server line with one that Quetzal can reach.":
    "Le script prend l’adresse du cluster dans votre contexte kubectl. Si seule votre machine joint cette adresse (127.0.0.1, un tunnel, un port-forward), remplacez-la dans la ligne server par une adresse que Quetzal peut joindre.",
  // Import from Pterodactyl
  "CPU limit": "Limite CPU",
  "e.g. 2 or 1500m (optional)": "ex. 2 ou 1500m (facultatif)",
  // File manager: copy, extract, bulk actions
  Archive: "Archiver",
  "Clear selection": "Tout désélectionner",
  Copy: "Copier",
  "Delete {n} selected items in {folder}, folders included?": "Supprimer les {n} éléments sélectionnés dans {folder}, dossiers compris ?",
  "Delete the item selected in {folder}, and what it holds if it is a folder?": "Supprimer l'élément sélectionné dans {folder}, et son contenu s'il s'agit d'un dossier ?",
  Extract: "Extraire",
  'Extract "{file}" here? Existing files with the same names are overwritten.':
    "Extraire « {file} » ici ? Les fichiers existants de même nom seront écrasés.",
  Modified: "Modifié",
  "Move to…": "Déplacer vers…",
  "Move {n} items to which folder? (path from the root)": "Déplacer {n} éléments vers quel dossier ? (chemin depuis la racine)",
  "Move the selected item to which folder? (path from the root)": "Déplacer l'élément sélectionné vers quel dossier ? (chemin depuis la racine)",
  "Select all": "Tout sélectionner",
  "{n} selected": "{n} sélectionné(s)",
  "Backups are not set up on this panel yet; an administrator has to configure a backup target first.":
    "Les sauvegardes ne sont pas encore configurées sur ce panel : un administrateur doit d’abord définir une cible de sauvegarde.",
  "Name saved.": "Nom enregistré.",
  "Port scans and server-list queries do not wake it; any other connection to its ports does.":
    "Les scans de ports et les requêtes de liste de serveurs ne le réveillent pas ; toute autre connexion à ses ports, si.",
  "Only a player joining wakes it: the server list shows it asleep, and port scanners are ignored.":
    "Seul un joueur qui se connecte le réveille : la liste des serveurs l’affiche endormi, et les scanners de ports sont ignorés.",
  "Reachable servers": "Serveurs joignables",
  "Servers given a database here reach this port of the host, and nothing else of it. Name a Service of the cluster in full: <service>.<namespace>.svc.cluster.local.":
    "Les serveurs qui ont une base ici joignent ce port de l'hôte, et rien d'autre. Nommez un Service du cluster en entier : <service>.<namespace>.svc.cluster.local.",
  "A game server cannot reach the others inside the cluster. Choose the ones this server may reach, such as the servers behind a Velocity or BungeeCord proxy: they then need not be exposed at all, and the proxy uses the address shown next to each.":
    "Un serveur de jeu ne peut pas joindre les autres à l'intérieur du cluster. Choisissez ceux que ce serveur peut joindre, comme les serveurs derrière un proxy Velocity ou BungeeCord : ils n'ont alors pas besoin d'être exposés, et le proxy utilise l'adresse indiquée à côté de chacun.",
  "No other server runs on this cluster.": "Aucun autre serveur ne tourne sur ce cluster.",
  "{slug} (deleted, or not visible to you)": "{slug} (supprimé, ou non visible pour vous)",
  "{value} (no longer offered)": "{value} (n'est plus proposé)",
  "Saved: it applies within a few seconds, without a restart.": "Enregistré : cela s'applique en quelques secondes, sans redémarrage.",
  "Only the displayed name changes: the server's address and ID stay the same.":
    "Seul le nom affiché change : l’adresse et l’identifiant du serveur restent les mêmes.",
  "A server's owner can invite someone by email. The link lets them accept from their account, and, if this is on, create one: it may own no server until you allow it, and reaches only the servers it is invited to.":
    "Le propriétaire d'un serveur peut inviter quelqu'un par e-mail. Le lien permet d'accepter depuis son compte et, si cette option est active, d'en créer un : ce compte ne peut posséder aucun serveur tant que vous ne l'autorisez pas, et n'accède qu'aux serveurs où il est invité.",
  "Accept as {username}": "Accepter en tant que {username}",
  "An account on this panel gets access at once.": "Un compte de ce panneau obtient l'accès immédiatement.",
  "An invitation can create an account": "Une invitation peut créer un compte",
  "Create an account": "Créer un compte",
  "Create my account and accept": "Créer mon compte et accepter",
  "Expires": "Expire le",
  "Go to the panel": "Aller au panneau",
  "Invitation sent to {email}. The link is good for 7 days.": "Invitation envoyée à {email}. Le lien est valable 7 jours.",
  "Invitations": "Invitations",
  "Invitations waiting": "Invitations en attente",
  "It was used, withdrawn, or is more than 7 days old. Ask whoever sent it for a new one.":
    "Elle a déjà servi, a été retirée ou date de plus de 7 jours. Demandez-en une nouvelle à la personne qui vous l'a envoyée.",
  "No subusers. Grant another account scoped access below, or invite someone by email.":
    "Aucun sous-utilisateur. Donnez ci-dessous un accès limité à un autre compte, ou invitez quelqu'un par e-mail.",
  "Not now": "Plus tard",
  "Not you? Sign out": "Ce n'est pas vous ? Déconnectez-vous",
  "Send invitation": "Envoyer l'invitation",
  "Sending…": "Envoi…",
  "Sign in to accept": "Se connecter pour accepter",
  "Someone": "Quelqu'un",
  "The link is good until {date}.": "Le lien est valable jusqu'au {date}.",
  "They get a link by email, to accept from their account or a new one.":
    "Cette personne reçoit un lien par e-mail, à accepter depuis son compte ou un nouveau.",
  "This invitation is no longer valid": "Cette invitation n'est plus valable",
  "This panel does not create accounts from invitations: sign in to the account you have here.":
    "Ce panneau ne crée pas de compte à partir d'une invitation : connectez-vous au compte que vous y avez.",
  "Username or email address": "Nom d'utilisateur ou adresse e-mail",
  "Withdraw": "Retirer",
  "Withdraw the invitation to {email}?": "Retirer l'invitation envoyée à {email} ?",
  "You are invited to {server}": "Vous avez une invitation pour {server}",
  "Your account reaches the servers it is invited to. Its email is {email}.":
    "Votre compte accède aux serveurs où il est invité. Son adresse e-mail est {email}.",
  "an account, or an address to invite": "un compte, ou une adresse à inviter",
  "{name} invited {email}, with access to:": "{name} a invité {email}, avec accès à :",
  "Finishing {name}…": "Finalisation de {name}…",
  "Resuming {name}: {sent} of {total}": "Reprise de {name} : {sent} sur {total}",
  "Sending {name}: {sent} of {total}": "Envoi de {name} : {sent} sur {total}",
  "Retry": "Réessayer",
  "Could not load security settings. No policy is shown until they are available.":
    "Impossible de charger les réglages de sécurité. Aucune politique n’est affichée tant qu’ils ne sont pas disponibles.",
  "Idle timeout (minutes)": "Délai d’inactivité (minutes)",
  "Discard unsaved changes?": "Abandonner les modifications non enregistrées ?",
  // API validation messages and diagnostic prefixes.
  "a password is at least 8 characters": "Le mot de passe doit contenir au moins 8 caractères.",
  "a username is 3 to 64 characters": "Le nom d’utilisateur doit contenir entre 3 et 64 caractères.",
  "a username is letters, digits, dots, dashes and underscores": "Le nom d’utilisateur accepte les lettres, chiffres, points, tirets et traits de soulignement.",
  "username already taken": "Ce nom d’utilisateur est déjà utilisé.",
  "invalid credentials": "Nom d’utilisateur ou mot de passe incorrect.",
  "current password is incorrect": "Le mot de passe actuel est incorrect.",
  "authentication required": "Veuillez vous connecter.",
  "credentials changed; authenticate again": "Vos identifiants ont changé. Veuillez vous reconnecter.",
  "invalid email": "L’adresse e-mail est invalide.",
  "another account uses this email address": "Un autre compte utilise déjà cette adresse e-mail.",
  "invalid or expired confirmation link": "Ce lien de confirmation est invalide ou a expiré.",
  "invalid or expired reset token": "Ce lien de réinitialisation est invalide ou a expiré.",
  "there is no address to confirm": "Aucune adresse e-mail n’est en attente de confirmation.",
  "the panel cannot send mail: an administrator has to set up email and the panel's public URL": "Un administrateur doit configurer l’envoi d’e-mails et l’URL publique du panneau avant de pouvoir envoyer un message.",
  "an account already uses this email address: sign in to it to accept the invitation": "Un compte utilise déjà cette adresse e-mail. Connectez-vous à ce compte pour accepter l’invitation.",
  "this panel does not create accounts from invitations; sign in to an existing account to accept": "Ce panneau ne crée pas de compte sur invitation. Connectez-vous à un compte existant pour l’accepter.",
  "the mail server refused this address": "Le serveur de messagerie a refusé cette adresse",
  "you already own this server": "Vous êtes déjà propriétaire de ce serveur.",
  "already configured": "Le panneau est déjà configuré.",
  "the setup code is missing or wrong: the panel prints it in its log (kubectl logs deploy/quetzal -c apiserver)": "Le code d’installation est absent ou incorrect. Retrouvez-le dans le journal du panneau (kubectl logs deploy/quetzal -c apiserver).",
  "Too many wrong two-factor codes: new browsers are refused for this account for some days. Sign in from one that signed in before, or ask an administrator to reset two-factor authentication.": "Trop de codes à deux facteurs erronés : les nouveaux navigateurs sont refusés pour ce compte pendant quelques jours. Connectez-vous depuis un navigateur déjà utilisé, ou demandez à un administrateur de réinitialiser la double authentification.",
  "Variable {variable} goes into the startup command as it is, where this value could change the command. Use letters, digits and ._/,:=+%@- without a dash at the start, or ask someone with the files permission.": "La variable {variable} entre telle quelle dans la commande de démarrage, que cette valeur pourrait changer. Utilisez des lettres, des chiffres et ._/,:=+%@- sans tiret au début, ou demandez à quelqu'un qui a la permission sur les fichiers.",
  "Only an administrator can raise or remove the memory and CPU limits of an administrator's server.": "Seul un administrateur peut relever ou retirer les limites de mémoire et de CPU du serveur d'un administrateur.",
  "too many requests, slow down": "Trop de requêtes. Veuillez patienter avant de réessayer.",
  "password service busy; retry shortly": "Le service de mots de passe est occupé. Réessayez dans un instant.",
  "cross-origin request blocked": "Requête bloquée car son origine ne correspond pas à celle du panneau.",
  "invalid body": "Le contenu de la requête est invalide.",
  "could not read body": "Impossible de lire le contenu de la requête.",
  "Bad Request": "La requête est invalide.",
  "Unauthorized": "Une connexion est nécessaire.",
  "Forbidden": "Cette action n’est pas autorisée.",
  "Not Found": "La ressource demandée est introuvable.",
  "name is required": "Le nom est obligatoire.",
  "name is required (<=190 chars)": "Le nom est obligatoire et ne doit pas dépasser 190 caractères.",
  "name must be a single line of text": "Le nom doit tenir sur une seule ligne.",
  "name produces an empty slug": "Le nom doit permettre de générer un identifiant non vide.",
  "name and template are required": "Le nom et le modèle sont obligatoires.",
  "template name is required": "Le nom du modèle est obligatoire.",
  "unknown template": "Ce modèle est inconnu.",
  "image is not one of the template's": "Cette image ne fait pas partie des images autorisées par le modèle.",
  "unsupported storage type (only pvc is supported)": "Ce type de stockage n’est pas pris en charge. Seul PVC est accepté.",
  "template declares invalid ports": "Le modèle déclare des ports invalides",
  "invalid template JSON": "Le JSON du modèle est invalide",
  "url is required": "L’URL est obligatoire.",
  "your account may not create servers; an administrator can allow it": "Votre compte ne peut pas créer de serveur. Un administrateur peut vous y autoriser.",
  "a memory limit is required": "Une limite mémoire est obligatoire.",
  "insufficient permissions": "Vous n’avez pas les permissions nécessaires.",
  "admin privileges required": "Des droits d’administration sont nécessaires.",
  "server is suspended by an administrator": "Ce serveur est suspendu par un administrateur.",
  "only the server's owner or an administrator can change its template": "Seul le propriétaire du serveur ou un administrateur peut changer son modèle.",
  "env is only accepted with a template change; set this template's variables through the server's variables instead": "Ce champ n’est accepté que lors d’un changement de modèle. Sinon, modifiez les variables dans les réglages du serveur.",
  "keep applies to a reinstall that deletes the files (wipeData); without it they are all kept": "La liste des fichiers à conserver s’applique uniquement à une réinstallation avec suppression des fichiers. Sinon, tous les fichiers sont conservés.",
  "at least one permission is required": "Au moins une permission est nécessaire.",
  "a role with that name already exists": "Un rôle portant ce nom existe déjà.",
  "superadmins already hold every admin permission": "Les superadmins disposent déjà de toutes les permissions d’administration.",
  "no such role": "Ce rôle n’existe pas.",
  "only a superadmin can create admin accounts": "Seul un superadmin peut créer un compte administrateur.",
  "only a superadmin can modify an admin account": "Seul un superadmin peut modifier un compte administrateur.",
  "only a superadmin can grant admin status": "Seul un superadmin peut accorder le statut d’administrateur.",
  "only a superadmin can delete an admin account": "Seul un superadmin peut supprimer un compte administrateur.",
  "cannot demote the last admin": "Le dernier administrateur ne peut pas être rétrogradé.",
  "cannot delete the last admin": "Le dernier administrateur ne peut pas être supprimé.",
  "cannot delete your own account": "Vous ne pouvez pas supprimer votre propre compte.",
  "The confirmation mail could not be sent. An administrator can check the email settings.": "Le mail de confirmation n’a pas pu être envoyé. Un administrateur peut vérifier les réglages de messagerie.",
  "The two-factor setup was started again meanwhile. Start over, with the new code to scan.": "La mise en place de la double authentification a été relancée entre-temps. Recommencez, avec le nouveau code à scanner.",
  "two-factor authentication is already enabled": "L’authentification à deux facteurs est déjà activée.",
  "two-factor authentication is not enabled": "L’authentification à deux facteurs n’est pas activée.",
  "start enrollment first": "Commencez par configurer l’authentification à deux facteurs.",
  "invalid code": "Le code d’authentification est invalide ou a déjà été utilisé.",
  "enable two-factor authentication on your own account before requiring it": "Activez l’authentification à deux facteurs sur votre compte avant de la rendre obligatoire.",
  "Enter the mail server's password again: it is kept only while the server, its port, its TLS mode and the username stay the same.": "Saisissez de nouveau le mot de passe du serveur de messagerie : il n’est conservé que si le serveur, son port, son mode TLS et l’identifiant restent les mêmes.",
  "invalid SSH public key": "La clé publique SSH est invalide.",
  "this key is already on your account": "Cette clé est déjà associée à votre compte.",
  "name and kubeconfig are required": "Le nom et le kubeconfig sont obligatoires.",
  "invalid kubeconfig": "Kubeconfig invalide",
  "a cluster with this name already exists": "Un cluster portant ce nom existe déjà.",
  "the local cluster has no stored kubeconfig": "Le cluster local n’a pas de kubeconfig enregistré.",
  "cannot delete the local cluster": "Le cluster local ne peut pas être supprimé.",
  "cluster still has servers; delete or move them first": "Ce cluster contient encore des serveurs. Déplacez-les ou supprimez-les d’abord.",
  "cluster is involved in an in-progress server transfer": "Ce cluster participe à un transfert de serveur en cours.",
  "server is already on that cluster": "Le serveur se trouve déjà sur ce cluster.",
  "a cluster transfer is in progress for this server": "Un transfert de cluster est en cours pour ce serveur.",
  "no transfer is in progress": "Aucun transfert n’est en cours.",
  "configure a backup target first (transfers move data through it)": "Configurez d’abord une cible de sauvegarde : les transferts l’utilisent pour déplacer les données.",
  "kind must be 'external' or 'managed'": "Le type doit être externe ou géré.",
  "host, port, adminUser and adminPassword are required for an external host": "Un hôte externe nécessite une adresse, un port et les identifiants de son administrateur.",
  "unknown database host": "Cet hôte de base de données est inconnu.",
  "an import into this database is waiting or running; cancel it, or wait for it to finish": "Un import vers cette base est en attente ou en cours. Annulez-le ou attendez sa fin.",
  "an import reads one of the server's files: it takes the files permission as well as the databases one": "Un import lit un fichier du serveur : les permissions fichiers et bases de données sont nécessaires.",
  "path is required: the SQL file to load, from the server's files": "Indiquez le chemin du fichier SQL à importer depuis les fichiers du serveur.",
  "path names the data directory, not a file": "Ce chemin désigne le dossier de données, pas un fichier.",
  "stop the server before importing: the game would write to the database while the file replaces it": "Arrêtez le serveur avant l’import pour éviter que le jeu écrive dans la base pendant son remplacement.",
  "an import is already waiting or running for this server; wait for it to finish, or cancel it": "Un import est déjà en attente ou en cours pour ce serveur. Attendez sa fin ou annulez-le.",
  "the import is loading the file; it cannot be stopped half way": "L’import charge le fichier et ne peut pas être arrêté à mi-parcours.",
  "the import has just started; it cannot be stopped half way": "L’import vient de démarrer et ne peut pas être arrêté à mi-parcours.",
  "endpoint and bucket are required": "Le point d’accès et le bucket sont obligatoires.",
  "accessKey, secretKey and repoPassword are required on first setup": "La configuration initiale nécessite la clé d’accès, la clé secrète et le mot de passe du dépôt.",
  "backups are not configured": "Les sauvegardes ne sont pas configurées.",
  "{max} backups of this server are already waiting, the most it can have. Wait for one to start, or cancel one.": "{max} sauvegardes de ce serveur attendent déjà, le maximum. Attendez que l’une démarre, ou annulez-en une.",
  "can only restore from a succeeded backup": "Seule une sauvegarde terminée avec succès peut être restaurée.",
  "restoring the databases takes the databases permission": "La restauration des bases nécessite la permission bases de données.",
  "stop the server before restoring (a live restore would corrupt the data volume)": "Arrêtez le serveur avant la restauration pour éviter de corrompre ses données.",
  "a restore is already waiting or running for this server; cancel it, or wait for it to finish": "Une restauration est déjà en attente ou en cours. Annulez-la ou attendez sa fin.",
  "this operation has just started; wait for it to finish before deleting it": "Cette opération vient de démarrer. Attendez sa fin avant de la supprimer.",
  "this operation is still running; wait for it to finish before deleting it": "Cette opération est encore en cours. Attendez sa fin avant de la supprimer.",
  "from is required: the email address the panel's mail comes from": "L’adresse e-mail d’expédition du panneau est obligatoire.",
  "reply-to": "Adresse de réponse",
  "no recipient (set your account email or pass one)": "Indiquez un destinataire ou configurez l’adresse e-mail de votre compte.",
  "The channel was changed meanwhile. Look at it again before saving.": "Le canal a été modifié entre-temps. Regardez-le de nouveau avant d’enregistrer.",
  "There are already {max} notification channels here, the most there can be. Delete one first.": "Il y a déjà {max} canaux de notification ici, le maximum. Supprimez-en un d’abord.",
  "The channel's setting {setting} must be at most {max} characters.": "Le réglage {setting} du canal doit faire {max} caractères au plus.",
  "A channel of type {type} has no setting {setting}.": "Un canal de type {type} n’a pas de réglage {setting}.",
  "unknown channel type": "Ce type de canal de notification est inconnu.",
  "invalid cron expression": "Expression cron invalide",
  "at least one task is required": "Au moins une tâche est nécessaire.",
  "path escapes the data directory": "Le chemin sort du dossier de données",
  "file management is temporarily unavailable (the data manager is starting, or a restore is in progress)": "Les fichiers sont temporairement indisponibles : leur gestionnaire démarre ou une restauration est en cours.",
  "refusing to delete the data root": "La racine du dossier de données ne peut pas être supprimée.",
  "missing 'to'": "La destination est obligatoire.",
  "choose a file or folder to copy": "Choisissez un fichier ou un dossier à copier.",
  "not an archive that can be extracted (.zip, .tar, .tar.gz/.tgz, .tar.bz2, .tar.xz)": "Format d’archive non pris en charge. Utilisez .zip, .tar, .tar.gz/.tgz, .tar.bz2 ou .tar.xz.",
  "a file upload needs the name of the file": "Le nom du fichier à téléverser est obligatoire.",
  "size must be between 1 byte and 64 GiB": "La taille doit être comprise entre 1 octet et 64 Gio.",
  "too many unfinished uploads; cancel some, or let them expire": "Trop de téléversements sont inachevés. Annulez-en certains ou attendez leur expiration.",
  "another request is working on this upload": "Une autre requête traite déjà ce téléversement.",
  "offset must be a byte count": "La position doit être un nombre d’octets.",
  "the piece goes past the size the upload was started with": "Ce morceau dépasse la taille déclarée du téléversement.",
  "only an administrator can set service annotations": "Seul un administrateur peut définir les annotations du Service.",
  "this operation belongs to the cluster transfer in progress; it can be deleted once the transfer has finished": "Cette opération fait partie du transfert de cluster en cours. Elle pourra être supprimée une fois le transfert terminé.",
  "backup not found": "Cette sauvegarde est introuvable.",
  "this backup was made to a backup target the panel no longer uses; it can be restored once that target is set again": "Cette sauvegarde se trouve sur une cible que le panneau n’utilise plus. Elle pourra être restaurée une fois cette cible remise en place.",
  "only a superadmin can change the backup runner image": "Seul un superadmin peut changer l’image qui exécute les sauvegardes.",
  "only a superadmin can change the address of a host that holds databases": "Seul un superadmin peut changer l’adresse d’un hôte qui contient des bases de données.",
  "only a superadmin can register a cluster or replace its kubeconfig": "Seul un superadmin peut enregistrer un cluster ou remplacer son kubeconfig.",
  "only a superadmin can choose the image of a managed database host": "Seul un superadmin peut choisir l’image d’un hôte de base de données géré.",
  "only a superadmin can change where backups go, their keys and their password": "Seul un superadmin peut changer la destination des sauvegardes, leurs clés et leur mot de passe.",
  "Only a superadmin can change the target. You can change how many snapshots are kept.":
    "Seul un superadmin peut modifier la cible. Vous pouvez changer le nombre d’instantanés conservés.",
  "the backup target was refused": "La cible de sauvegarde a été refusée",
  "channel not found": "Ce canal de notification est introuvable.",
  "Through the panel's mail server, a server's channel writes only to its owner and subusers, and {address} is not one. Give the channel an SMTP server of its own to write to it.": "Par le serveur de messagerie du panneau, le canal d’un serveur n’écrit qu’à son propriétaire et à ses sous-utilisateurs, et {address} n’en fait pas partie. Donnez au canal son propre serveur SMTP pour lui écrire.",
  "through the panel's mail server, a server's channel sends from the panel's address: leave the sender empty, or give the channel an SMTP server of its own": "Par le serveur de messagerie du panneau, le canal d’un serveur écrit depuis l’adresse du panneau. Laissez l’expéditeur vide, ou donnez au canal son propre serveur SMTP.",
  "a sender is required with an SMTP server of the channel's own": "L’expéditeur est obligatoire lorsque le canal a son propre serveur SMTP.",
  "only a superadministrator can choose the sender of mail sent through the panel's mail server": "Seul un superadmin peut choisir l’expéditeur des e-mails envoyés par le serveur de messagerie du panneau.",
  "the panel's email settings have no SMTP server for this channel to use: give it a host and a sender": "Le panneau n’a pas de serveur SMTP que ce canal puisse utiliser. Indiquez un serveur et un expéditeur.",
  "the URL must be an http:// or https:// address": "L’URL doit commencer par http:// ou https://.",
  "cluster not found": "Ce cluster est introuvable.",
  "target cluster unavailable": "Le cluster du serveur est indisponible",
  "Unknown cluster: {cluster}.": "Cluster inconnu : {cluster}.",
  "unknown target cluster": "Le cluster de destination est inconnu.",
  "could not reach the server's cluster": "Impossible de joindre le cluster du serveur.",
  "Invalid CPU limit: {cpu}.": "Limite CPU invalide : {cpu}.",
  "A CPU limit is required: the server's owner has a CPU quota.": "Une limite CPU est obligatoire : le propriétaire du serveur a un quota CPU.",
  "The CPU limit {cpu} cannot be negative.": "La limite CPU {cpu} ne peut pas être négative.",
  "the host's addresses are not the ones approved: reload them and approve again": "Les adresses de l’hôte ne sont plus celles affichées. Rechargez-les, puis approuvez de nouveau.",
  "this database host is full": "Cet hôte de bases de données est plein.",
  "This host still has {databases} database(s). Delete them first.": "Cet hôte contient encore {databases} base(s) de données. Supprimez-les d’abord.",
  "namespace must be named \"quetzal-db-<name>\" — Quetzal owns and deletes the namespace of a managed host, so it will not take over one it did not create": "Le namespace doit s’appeler « quetzal-db-<nom> » : Quetzal possède et supprime celui d’un hôte géré, et n’en reprend pas un qu’il n’a pas créé.",
  "another database host already uses this namespace": "Un autre hôte de bases de données utilise déjà ce namespace.",
  "host not found": "Cet hôte est introuvable.",
  "adminPassword is required when host, port or adminUser changes": "Saisissez de nouveau le mot de passe de l’administrateur : l’adresse, le port ou l’identifiant change.",
  "invalid TLS settings": "Réglages TLS invalides",
  "adminPassword is required when tlsMode is weakened or tlsCA changes": "Saisissez de nouveau le mot de passe de l’administrateur : la vérification TLS change.",
  "a database import of this server is waiting or running; it has to finish, or be cancelled from the databases, first": "Un import de base de données est en attente ou en cours sur ce serveur. Il doit se terminer, ou être annulé depuis les bases de données.",
  "database not found": "Cette base de données est introuvable.",
  "could not provision database": "La base de données n’a pas pu être créée",
  "a server can have at most {max} databases; delete one first": "Un serveur a au plus {max} bases de données ; supprimez-en une d’abord.",
  "this database's password is already being changed; try again in a minute": "Le mot de passe de cette base est déjà en cours de changement ; réessayez dans une minute.",
  "The password was changed, but the database host did not let Quetzal close the connections opened with the old one: they last until they end.":
    "Le mot de passe est changé, mais l’hôte de bases de données n’a pas laissé Quetzal fermer les connexions ouvertes avec l’ancien : elles durent jusqu’à leur fin.",
  "the database password could not be changed": "Le mot de passe de la base n’a pas pu être changé.",
  "could not fetch egg": "L’egg n’a pas pu être téléchargé",
  "invalid egg": "Egg invalide",
  "that looks like a web page, not an egg: use the raw JSON file (on GitHub, the \"Raw\" button)": "Cela ressemble à une page web, pas à un egg. Utilisez le fichier JSON brut (sur GitHub, le bouton « Raw »).",
  "{host} is not a host name or an IP address. Give the one players connect to, without scheme or port (play.example.com).": "{host} n’est ni un nom d’hôte ni une adresse IP. Indiquez celui auquel les joueurs se connectent, sans protocole ni port (play.example.com).",
  "Unknown event type: {type}.": "Type d’événement inconnu : {type}.",
  "Invalid exposure type: {type}.": "Type d’exposition invalide : {type}.",
  "cannot publish a server that declares no ports": "Un serveur sans port ne peut pas être publié.",
  "stopped: you no longer have access to this server's files, or the server was suspended, restored or moved meanwhile": "Interrompu : vous n’avez plus accès aux fichiers de ce serveur, ou il a été suspendu, restauré ou déplacé entre-temps.",
  "stopped: the panel's database has not answered for a while, so your access to this server's files could not be checked; try again later": "Interrompu : la base de données du panneau ne répond plus depuis un moment, votre accès aux fichiers de ce serveur n’a donc pas pu être vérifié. Réessayez plus tard.",
  "the panel's database is not answering; try again in a moment": "La base de données du panneau ne répond pas. Réessayez dans un instant.",
  "you already have {max} file operations under way; wait for one to end": "Vous avez déjà {max} opérations sur des fichiers en cours ; attendez que l’une se termine.",
  "too many copies, archives or extractions under way on this server: at most {max} for an account and {total} in all; wait for one to end": "Trop de copies, d’archives ou d’extractions en cours sur ce serveur : {max} au plus par compte et {total} en tout ; attendez que l’une se termine.",
  "you already have {max} consoles open; close some, then reload this page": "Vous avez déjà {max} consoles ouvertes ; fermez-en, puis rechargez cette page.",
  "this server's files could not be reached; try again, and tell an administrator if it goes on": "Les fichiers de ce serveur n’ont pas pu être joints ; réessayez, et prévenez un administrateur si cela dure.",
  "{name} is given twice.": "{name} est indiqué deux fois.",
  "Invalid file name: {name}.": "Nom de fichier invalide : {name}.",
  "no files given": "Aucun fichier n’est indiqué.",
  "At most {max} files at once.": "Au plus {max} fichiers à la fois.",
  "file management is unavailable": "Les fichiers sont indisponibles",
  "Wakes an hour per address must be between 0 (no limit) and {max}.": "Les réveils par heure et par adresse doivent être compris entre 0 (aucune limite) et {max}.",
  "this address has woken the server as often as it may in an hour": "Cette adresse a réveillé le serveur autant de fois qu’elle le peut en une heure.",
  "The limit per address must be between 0 (the default) and {max}.": "La limite par adresse doit être comprise entre 0 (la valeur par défaut) et {max}.",
  "ifExists must be \"replace\" or \"copy\"": "ifExists doit valoir « replace » ou « copy ».",
  "image is empty": "L’image est obligatoire.",
  "no import is waiting for this database": "Aucun import n’est en attente pour cette base.",
  "invalid id": "L’identifiant est invalide.",
  "this invitation is no longer valid": "Cette invitation n’est plus valable.",
  "invitation not found": "Cette invitation est introuvable.",
  "the invitation could not be sent; an administrator can check the email settings": "L’invitation n’a pas pu être envoyée. Un administrateur peut vérifier les réglages d’e-mail.",
  "This server already has {invitations} open invitations. Withdraw some first.": "Ce serveur a déjà {invitations} invitations en attente. Retirez-en d’abord.",
  "key not found": "Cette clé est introuvable.",
  "only an administrator can expose a server through a load balancer": "Seul un administrateur peut exposer un serveur par un load balancer.",
  "Invalid memory limit: {memory}.": "Limite mémoire invalide : {memory}.",
  "Memory limit {memory} is too small. Include a unit such as 4Gi or 512Mi.": "La limite mémoire {memory} est trop petite. Ajoutez une unité, par exemple 4Gi ou 512Mi.",
  "This route does not take {method}.": "Cette route n’accepte pas {method}.",
  "Name must be at most {max} characters.": "Le nom ne doit pas dépasser {max} caractères.",
  "a node port is chosen in the panel's range, {min} to {max}": "Un port de nœud se choisit dans la plage du panneau, de {min} à {max}.",
  "this node port is already given to a server": "Ce port de nœud est déjà attribué à un serveur.",
  "this server has no port {port} to give a node port": "Ce serveur n’a pas de port {port} auquel donner un port de nœud.",
  "only an administrator can choose a node port": "Seul un administrateur peut choisir un port de nœud.",
  "this server is not published on node ports": "Ce serveur n’est pas publié sur des ports de nœud.",
  "The node port for {port} must be a number of the panel's range.": "Le port de nœud de {port} doit être un numéro de la plage du panneau.",
  "Node port for {port}": "Port de nœud de {port}",
  "In the panel's range, and free. Players have to use the new address from then on. A port another server has just left is free once that server's change is applied.":
    "Dans la plage du panneau, et libre. Les joueurs devront ensuite utiliser la nouvelle adresse. Un port qu'un autre serveur vient de quitter est libre une fois ce changement appliqué.",
  "no node port is free in the panel's range": "Aucun port de nœud n’est libre dans la plage du panneau.",
  "delivery failed": "La notification n’a pas pu être envoyée",
  "notifications are not enabled": "Les notifications ne sont pas activées.",
  "change your own password and email address from your account page": "Changez votre mot de passe et votre adresse e-mail depuis la page de votre compte.",
  "only the owner can manage access": "Seul le propriétaire peut gérer les accès.",
  "The path {path} is outside the data directory.": "Le chemin {path} sort du dossier de données.",
  "Invalid permission: {permission}.": "Permission invalide : {permission}.",
  "could not read the pod": "Impossible de lire le pod",
  "The port {port} is given twice.": "Le port {port} est indiqué deux fois.",
  "Invalid port {port}: it must be between 1 and 65535.": "Port invalide : {port}. Il doit être compris entre 1 et 65535.",
  "The port name {name} is given twice.": "Le nom de port {name} est indiqué deux fois.",
  "The port name {name} must be lowercase letters, digits and dashes, with at least one letter, starting and ending with a letter or a digit.": "Le nom de port {name} doit se composer de minuscules, de chiffres et de tirets, avec au moins une lettre, et commencer et finir par une lettre ou un chiffre.",
  "The port name {name} is too long: 15 characters at most.": "Le nom de port {name} est trop long : 15 caractères au plus.",
  "only one port can be primary": "Un seul port peut être le port principal.",
  "A server may have at most {max} port numbers. An administrator can give it more.": "Un serveur peut avoir au plus {max} numéros de port. Un administrateur peut lui en donner davantage.",
  "action must be start|stop|restart|kill": "L’action doit être start, stop, restart ou kill.",
  "Invalid protocol {protocol}: it must be TCP or UDP.": "Protocole invalide : {protocol}. Il doit être TCP ou UDP.",
  "The PROXY protocol needs hibernation enabled with the transparent proxy. Turn off the game's own PROXY setting first, then this one.": "Le protocole PROXY nécessite l’hibernation avec le proxy transparent. Coupez d’abord le réglage PROXY du jeu, puis celui-ci.",
  "only an administrator can set the public address": "Seul un administrateur peut définir l’adresse publique.",
  "{host} is not a host name or an IP address.": "{host} n’est ni un nom d’hôte ni une adresse IP.",
  "The public port {value} for {port} is out of range.": "Le port public {value} pour {port} est hors limites.",
  "The server has no port {port} to publish.": "Le serveur n’a pas de port {port} à publier.",
  "A memory, CPU or storage amount is out of range: at most {max}.": "Une quantité de mémoire, de CPU ou de stockage est hors limites : au plus {max}.",
  "CPU quota exceeded: {max}m.": "Quota CPU dépassé : {max}m.",
  "a quota is -1 (unlimited), 0 (none) or a bound": "Un quota vaut -1 (illimité), 0 (aucun) ou une limite.",
  "Memory quota exceeded: {max} MB.": "Quota mémoire dépassé : {max} Mo.",
  "Server quota reached: at most {max} servers.": "Quota atteint : au maximum {max} serveurs.",
  "Storage quota exceeded: {max} MB.": "Quota de stockage dépassé : {max} Mo.",
  "You cannot change the settings of {server}, so you cannot open it to another server.": "Vous ne pouvez pas modifier les réglages de {server}, donc pas l’ouvrir à un autre serveur.",
  "{server} runs on another cluster: servers reach each other only inside one.": "{server} tourne sur un autre cluster : les serveurs ne se joignent qu’au sein d’un même cluster.",
  "There is no server {server}.": "Il n’y a pas de serveur {server}.",
  "A server may reach at most {max} others.": "Un serveur peut en joindre au plus {max} autres.",
  "invalid list of files to keep": "La liste des fichiers à conserver est invalide",
  "a restore of this server's data is waiting or running; it has to finish, or be cancelled from the backups, first": "Une restauration de ce serveur est en attente ou en cours. Elle doit se terminer, ou être annulée depuis les sauvegardes.",
  "This role is assigned to {users} account(s). Reassign them first.": "Ce rôle est attribué à {users} compte(s). Changez d’abord leur rôle.",
  "role not found": "Ce rôle est introuvable.",
  "no such API route": "Cette route de l’API n’existe pas.",
  "the schedule is running; disable it before changing its tasks": "La planification est en cours. Désactivez-la avant de changer ses tâches.",
  "This server already has {max} schedules, the most it can have. Delete one first.": "Ce serveur a déjà {max} planifications, le maximum. Supprimez-en une d’abord.",
  "schedule not found": "Cette planification est introuvable.",
  "invalid sender": "Expéditeur invalide",
  "no pod for this server yet — start it to run the install": "Ce serveur n’a pas encore de pod. Démarrez-le pour lancer l’installation.",
  "server not found": "Ce serveur est introuvable.",
  "server is not running": "Ce serveur n’est pas en marche.",
  "server is not suspended": "Ce serveur n’est pas suspendu.",
  "a server does not need to reach itself": "Un serveur n’a pas besoin de se joindre lui-même.",
  "this server has no owner; an administrator must reassign it before its resources can change": "Ce serveur n’a plus de propriétaire. Un administrateur doit le réattribuer avant de pouvoir changer ses ressources.",
  "this needs a signed-in session: an API key cannot change the account's address, password, two-factor setting or keys": "Cette action demande une session ouverte : une clé d’API ne peut changer ni l’adresse, ni le mot de passe, ni la double authentification, ni les clés du compte.",
  "this needs a signed-in session: an API key cannot change who administers the panel, their credentials, or the panel's mail and sign-in settings": "Cette action demande une session ouverte : une clé d’API ne peut changer ni qui administre le panneau, ni leurs identifiants, ni les réglages de messagerie et de connexion du panneau.",
  "could not read SFTP service": "Impossible de lire le service SFTP.",
  "only an administrator can change a server's startup command; its variables are edited with the server's settings": "Seul un administrateur peut changer la commande de démarrage d’un serveur. Ses variables se modifient dans ses réglages.",
  "the startup command contains a NUL byte": "La commande de démarrage contient un octet nul.",
  "The startup command is longer than {max} bytes.": "La commande de démarrage dépasse {max} octets.",
  "your account may not have storage, which every server needs; an administrator can allow it": "Votre compte n’a pas droit au stockage, dont chaque serveur a besoin. Un administrateur peut vous l’accorder.",
  "Invalid storage size {size}. Use a quantity such as 10Gi or 500Mi.": "Taille de stockage invalide : {size}. Utilisez une quantité telle que 10Gi ou 500Mi.",
  "Storage size {size} must be greater than zero.": "La taille de stockage {size} doit être supérieure à zéro.",
  "Task {task} has an invalid action.": "L’action de la tâche {task} est invalide.",
  "Unknown task action: {action}.": "Action de tâche inconnue : {action}.",
  "Task {task} needs a command.": "La tâche {task} nécessite une commande.",
  "Task {task}: the command is longer than {max} characters.": "Tâche {task} : la commande dépasse {max} caractères.",
  "Task {task}: the delay must be between 0 and {max} seconds.": "Tâche {task} : le délai doit être compris entre 0 et {max} secondes.",
  "Scheduling the action {action} needs the {permission} permission on this server.": "Planifier l’action {action} nécessite la permission {permission} sur ce serveur.",
  "Too many done lines, or too large together: the maximum is {max}.": "Trop de lignes de fin de démarrage, ou trop longues à elles toutes : le maximum est {max}.",
  "A regular expression of the template is too large ({where}).": "Une expression régulière du modèle est trop grande ({where}).",
  "Too many tasks: the maximum is {max}.": "Trop de tâches : le maximum est {max}.",
  "No free identifier for a copy of {slug}.": "Aucun identifiant libre pour une copie de {slug}.",
  "dataPath must be an absolute, already-clean directory other than \"/\" (e.g. /home/container)": "dataPath doit être un dossier absolu, sans « .. » ni « // », autre que « / » (par exemple /home/container).",
  "A template {name} already exists, used by {servers} server(s).": "Un modèle {name} existe déjà, utilisé par {servers} serveur(s).",
  "{servers} server(s) still use this template.": "{servers} serveur(s) utilisent encore ce modèle.",
  "template not found": "Ce modèle est introuvable.",
  "the target template offers no image to run": "Le nouveau modèle ne propose aucune image à exécuter.",
  "this server's template has no install script to run": "Le modèle de ce serveur n’a pas de script d’installation à exécuter.",
  "the target template has no install step, so nothing would wipe the data; switch without wiping, or delete the files first": "Le nouveau modèle n’a pas d’étape d’installation : rien n’effacerait les données. Changez de modèle sans effacer, ou supprimez d’abord les fichiers.",
  "Unknown time zone {timeZone}. Use an IANA name such as Europe/Paris.": "Fuseau horaire inconnu : {timeZone}. Utilisez un nom IANA tel que Europe/Paris.",
  "the transfer changed meanwhile; reload the page": "Le transfert a changé entre-temps. Rechargez la page.",
  "The cluster {cluster} and the target {targetCluster} are two different clusters.": "Le cluster {cluster} et la cible {targetCluster} sont deux clusters différents.",
  "name the target cluster": "Indiquez le cluster de destination.",
  "this panel requires two-factor authentication — enable it in Account to continue": "Ce panneau impose l’authentification à deux facteurs. Activez-la dans votre compte pour continuer.",
  "switch off your own two-factor authentication from your account page": "Désactivez votre propre double authentification depuis la page de votre compte.",
  "requireTwoFactor must be \"off\", \"admins\" or \"all\"": "La règle de double authentification doit être « off », « admins » ou « all ».",
  "the upload is not complete yet": "Le téléversement n’est pas encore complet.",
  "kind must be \"file\" or \"archive\"": "Le type doit être « file » ou « archive ».",
  "a piece needs its Content-Length": "Un morceau doit indiquer sa taille (Content-Length).",
  "a file or a folder with this name already exists": "Un fichier ou un dossier porte déjà ce nom.",
  "/{path} is not UTF-8 text: saving it from here would damage it.": "/{path} n'est pas du texte UTF-8 : l'enregistrer d'ici l'abîmerait.",
  "creating a file needs its Content-Length": "Créer un fichier demande sa taille (Content-Length).",
  "no such upload; it may have expired": "Ce téléversement est introuvable. Il a peut-être expiré.",
  "the upload is not where this piece starts": "Le téléversement n’en est pas à la position de ce morceau.",
  "a piece may hold at most 32 MiB": "Un morceau ne peut pas dépasser 32 Mio.",
  "the piece was written, but its size could not be read back": "Le morceau a été écrit, mais sa taille n’a pas pu être relue.",
  "user already owns this server": "Ce compte est déjà propriétaire du serveur.",
  "user not found": "Ce compte est introuvable.",
  "{username} owns {servers} server(s). Deleting the account would hand them over, which needs the {permission} admin permission.": "{username} possède {servers} serveur(s). Supprimer le compte les transmettrait, ce qui nécessite la permission d’administration {permission}.",
  "Variable {variable} must be one of {options}.": "La variable {variable} doit être choisie parmi {options}.",
  "Variable {variable} cannot be edited.": "La variable {variable} ne peut pas être modifiée.",
  "Variable {variable} is too long: {size} KiB, at most {max}.": "La variable {variable} est trop longue : {size} Kio, au plus {max}.",
  "The server's variables are too long together: {size} KiB, at most {max}.": "Les variables du serveur sont trop longues au total : {size} Kio, au plus {max}.",
  "This account already has {max} API keys, the most it can hold; delete one first.": "Ce compte a déjà {max} clés d’API, le maximum ; supprimez-en une d’abord.",
  "This account already has {max} SSH keys, the most it can hold; delete one first.": "Ce compte a déjà {max} clés SSH, le maximum ; supprimez-en une d’abord.",
  "This SSH key is too long: at most {max} KiB.": "Cette clé SSH est trop longue : au plus {max} Kio.",
  "Variable {variable} is required.": "La variable {variable} est obligatoire.",
  "Variable {variable}: {detail}": "Variable {variable} : {detail}",
  "Unknown variable: {variable}.": "Variable inconnue : {variable}.",
  "A server's volume may be at most {max}. An administrator can create a bigger one.": "Le volume d’un serveur ne peut pas dépasser {max}. Un administrateur peut en créer un plus grand.",
  "The wake protocol of the template is not one Quetzal knows.": "Quetzal ne connaît pas le protocole de réveil du modèle.",
  "the mail could not be sent": "L’e-mail n’a pas pu être envoyé",
  "a username starts with a letter or a digit": "Le nom d’utilisateur doit commencer par une lettre ou un chiffre.",
  "No servers yet.": "Aucun serveur pour l’instant.",
  "Your account cannot create servers. Ask an administrator to enable creation.":
    "Votre compte ne peut pas créer de serveur. Demandez à un administrateur d’autoriser la création.",
  Backup: "Sauvegarde",
  "Checking…": "Vérification…",
  "Check access again": "Vérifier à nouveau mes droits",
  "Public address, node ports and Service annotations": "Adresse publique, ports de nœud et annotations du Service",
  "Public host": "Hôte public",
  "What players type when a router or a DNS name stands between them and the cluster. Shown in place of the address worked out; nothing in the cluster changes.":
    "Ce que tapent les joueurs quand une box ou un nom DNS se trouve entre eux et le cluster. Affiché à la place de l’adresse calculée ; rien ne change dans le cluster.",
  "Public port for {port}": "Port public de {port}",
  "Service annotations": "Annotations du Service",
  "One key=value per line, copied onto the server's Service: an external-dns name, a MetalLB pool, a cloud load balancer's options. Leave empty to remove them.":
    "Une paire clé=valeur par ligne, recopiée sur le Service du serveur : un nom external-dns, un pool MetalLB, les options d’un load balancer cloud. Laisser vide pour les retirer.",
  "This line is not key=value: {line}": "Cette ligne n’est pas de la forme clé=valeur : {line}",
  "The public port for {port} must be between 1 and 65535.": "Le port public de {port} doit être compris entre 1 et 65535.",
  "Saved. The address shown follows within a few seconds.": "Enregistré. L’adresse affichée suit d’ici quelques secondes.",
  "{n} of {total} namespaces on {cluster} have no server in the database":
    "{n} namespaces sur {total} de {cluster} n’ont plus de serveur dans la base",
  "That is too many to delete on its own, so none is deleted. If the database was restored from a backup, they are not orphans: delete the namespaces by hand once you are sure.":
    "C’est trop pour les supprimer seul : aucun n’est supprimé. Si la base a été restaurée depuis une sauvegarde, ce ne sont pas des orphelins : supprimez les namespaces à la main quand vous en êtes sûr.",
  "Each is deleted, volume included, after {hours} h unless its server comes back. If the database was just restored from a backup, stop the controller and check before then.":
    "Chacun est supprimé, volume compris, au bout de {hours} h, sauf si son serveur revient. Si la base vient d’être restaurée depuis une sauvegarde, arrêtez le contrôleur et vérifiez avant.",
  "Servers moved to another cluster still have their old copy":
    "Des serveurs déplacés ont encore leur ancienne copie sur le cluster d’origine",
  "These copies are stopped, and the controller goes on trying to delete them. If a cluster is gone for good, remove it from the clusters.":
    "Ces copies sont arrêtées, et le contrôleur continue d’essayer de les supprimer. Si un cluster a disparu pour de bon, retirez-le des clusters.",

  // What a status, an operation or a line of the activity says (notes.ts)
  "{username}: {permissions}":
    "{username} : {permissions}",
  "{username}: {permissions} (invitation to {email})":
    "{username} : {permissions} (invitation à {email})",
  "{username}: none":
    "{username} : aucun",
  "the stored backup credentials cannot be read":
    "les identifiants de sauvegarde enregistrés ne peuvent pas être lus",
  "snapshot deletion failed; retrying (the snapshot may already have been removed)":
    "la suppression de l’instantané a échoué ; nouvel essai en cours (l’instantané est peut-être déjà supprimé)",
  "backup #{backup} failed":
    "la sauvegarde n° {backup} a échoué",
  "keeps the last {count}":
    "garde les {count} dernières",
  "this backup was made to another backup target than the current one, which doesn't hold it: point the backup settings back at the target it was made to first":
    "cette sauvegarde a été faite vers une autre cible que l’actuelle, qui ne la contient pas : remettez d’abord sa cible d’origine dans les réglages des sauvegardes",
  "the backup holds no dump of database {database}":
    "la sauvegarde ne contient pas de copie de la base {database}",
  "{cluster} (new kubeconfig)":
    "{cluster} (nouveau kubeconfig)",
  "{container} cannot be configured":
    "{container} ne peut pas être configuré",
  "the container keeps stopping right after it starts (CrashLoopBackOff)":
    "le conteneur s’arrête sans cesse juste après son démarrage (CrashLoopBackOff)",
  "{container} cannot be created":
    "{container} ne peut pas être créé",
  "container exited (code {exitCode}) and was restarted: {restarts} so far":
    "le conteneur s’est arrêté (code {exitCode}) et a été redémarré : {restarts} fois jusqu’ici",
  "container restarted: {restarts} so far":
    "conteneur redémarré : {restarts} fois jusqu’ici",
  "the host of database {database} no longer exists":
    "l’hôte de la base {database} n’existe plus",
  "{host} (image {image})":
    "{host} (image {image})",
  "database {database} could not be dumped":
    "la base {database} n’a pas pu être copiée",
  "database {database} could not be emptied":
    "la base {database} n’a pas pu être vidée",
  "could not list what database {database} holds":
    "impossible de lister le contenu de la base {database}",
  "database {database} could not be loaded, and holds part of the backup":
    "la base {database} n’a pas pu être rechargée et ne contient qu’une partie de la sauvegarde",
  "the password of database {database} cannot be read":
    "le mot de passe de la base {database} ne peut pas être lu",
  "could read the passwords of the server's databases: rotate them":
    "pouvait lire les mots de passe des bases du serveur : changez-les",
  "could not connect to database {database}":
    "connexion impossible à la base {database}",
  "not restored, the server no longer has them: {databases}":
    "non restaurées, le serveur ne les a plus : {databases}",
  "the dumps of the server's databases take more than {limit}, the most a backup or a restore may use":
    "les copies des bases du serveur dépassent {limit}, le maximum pour une sauvegarde ou une restauration",
  "address removed":
    "adresse retirée",
  "confirmation sent to {email}":
    "confirmation envoyée à {email}",
  "confirmed {email}":
    "{email} confirmée",
  "every file was copied: {file} was not applied":
    "tous les fichiers ont été copiés : {file} n’a pas été appliqué",
  "every file was copied: {file} could not be read":
    "tous les fichiers ont été copiés : {file} n’a pas pu être lu",
  "the image name {image} for {container} is not valid":
    "le nom d’image {image} pour {container} n’est pas valide",
  "{file} loaded into database {database}":
    "{file} chargé dans la base {database}",
  "the database it was to load no longer exists":
    "la base à charger n’existe plus",
  "loading {file} into database {database} failed":
    "le chargement de {file} dans la base {database} a échoué",
  "{file} is not in the server's files":
    "{file} n’est pas dans les fichiers du serveur",
  "{file} is not a gzip file, or it is damaged":
    "{file} n’est pas un fichier gzip, ou il est abîmé",
  "{file} is not a file":
    "{file} n’est pas un fichier",
  "{file} leads outside the server's files":
    "{file} mène hors des fichiers du serveur",
  "{file} cannot be read":
    "{file} ne peut pas être lu",
  "it never started: the server was still running {minutes} min after the request, so nothing was imported":
    "elle n’a jamais commencé : le serveur tournait encore {minutes} min après la demande, rien n’a été importé",
  "the import stopped, and database {database} holds part of the file":
    "l’importation s’est arrêtée et la base {database} ne contient qu’une partie du fichier",
  "running {step}":
    "étape {step} en cours",
  "the operation failed without saying why":
    "l’opération a échoué sans dire pourquoi",
  "the operation's Job is missing; an administrator must inspect and drain its pods before releasing the server (the operation will not be replayed)":
    "le Job de l’opération a disparu ; un administrateur doit examiner et vider ses pods avant de libérer le serveur (l’opération ne sera pas rejouée)",
  "the operation's Job is missing but its pods remain; an administrator must recover the Job before releasing the server":
    "le Job de l’opération a disparu mais ses pods restent ; un administrateur doit retrouver le Job avant de libérer le serveur",
  "the operation's Job was replaced; an administrator must inspect its pods before releasing the server":
    "le Job de l’opération a été remplacé ; un administrateur doit examiner ses pods avant de libérer le serveur",
  "the stored operation cannot be read; an administrator has to step in":
    "l’opération enregistrée est illisible ; un administrateur doit intervenir",
  "no longer {server}":
    "plus {server}",
  "now reached by {server}":
    "désormais joint par {server}",
  "no longer reached by {server}":
    "n’est plus joint par {server}",
  "no node can hold its data":
    "aucun nœud ne peut accueillir ses données",
  "no node can run it":
    "aucun nœud ne peut le faire tourner",
  "the node {node}, which holds its data, is not responding":
    "le nœud {node}, qui porte ses données, ne répond pas",
  "no node port is left for this server's {object}; an administrator can widen the panel's range, or free some":
    "plus aucun port de nœud pour ce serveur ({object}) ; un administrateur peut élargir la plage du panneau ou en libérer",
  "this server's {object} could not be put in place; the controller retries and logs why":
    "une ressource de ce serveur n’a pas pu être mise en place ({object}) ; le contrôleur réessaie et en écrit la raison dans ses logs",
  "Kubernetes refused this server's {object}":
    "Kubernetes a refusé une ressource de ce serveur ({object})",
  "#{backup} (cancelled before it started)":
    "n° {backup} (annulée avant d’avoir commencé)",
  "the node stopped it":
    "le nœud l’a arrêtée",
  "it needed more than {limit} of memory, the most it may use":
    "il lui fallait plus de {limit} de mémoire, son maximum",
  "it never started: the server was suspended first":
    "elle n’a jamais commencé : le serveur a été suspendu avant",
  "the cluster refuses to create its pod":
    "le cluster refuse de créer son pod",
  "port {port} is published on node port {nodePort}: the cluster had already given node port {taken} to another Service":
    "le port {port} est publié sur le port de nœud {nodePort} : le cluster avait déjà donné le port de nœud {taken} à un autre Service",
  "the repository password does not open this server's backups: they were made with another one":
    "le mot de passe du dépôt n’ouvre pas les sauvegardes de ce serveur : elles ont été faites avec un autre",
  "restarting: the game is stopped first, and starts again once it is down":
    "redémarrage : le jeu est d’abord arrêté, et repart une fois éteint",
  "nothing was restored: the paths backup #{backup} left out could not be read back":
    "rien n’a été restauré : les chemins écartés de la sauvegarde n° {backup} n’ont pas pu être relus",
  "restoring backup #{backup} failed":
    "la restauration de la sauvegarde n° {backup} a échoué",
  "it never started: the server's data was still in use {minutes} min after the request, so nothing was restored":
    "elle n’a jamais commencé : les données du serveur servaient encore {minutes} min après la demande, rien n’a été restauré",
  "the backup it restores no longer exists":
    "la sauvegarde à restaurer n’existe plus",
  "the schedule stopped on an internal error":
    "la planification s’est arrêtée sur une erreur interne",
  "error: no tasks":
    "erreur : aucune tâche",
  "the controller restarted mid-chain and the rest was {minutes} min overdue; not run":
    "le contrôleur a redémarré en cours de route et la suite avait {minutes} min de retard ; elle n’a pas été lancée",
  "“{schedule}”":
    "« {schedule} »",
  "carried on after the controller restarted":
    "reprise après un redémarrage du contrôleur",
  "removed (server deleted)":
    "retirée (serveur supprimé)",
  "the server could not be read":
    "le serveur n’a pas pu être lu",
  "Kubernetes stopped the game: it wrote more than {limit} outside the server's files (/tmp, for one); an administrator can change this limit":
    "Kubernetes a arrêté le jeu : il a écrit plus de {limit} hors des fichiers du serveur (dans /tmp par exemple) ; un administrateur peut changer cette limite",
  "hibernated after inactivity":
    "en hibernation après une période d’inactivité",
  "ran out of memory (OOMKilled) and was restarted: {restarts} so far":
    "a manqué de mémoire (OOMKilled) et a été redémarré : {restarts} fois jusqu’ici",
  "is up and running":
    "est démarré et prêt",
  "is stopped":
    "est arrêté",
  "SFTP is enabled but no system image is configured (set QUETZAL_IMAGE); SFTP will not start":
    "SFTP est activé mais aucune image système n’est configurée (définissez QUETZAL_IMAGE) ; SFTP ne démarrera pas",
  "SFTP is published on node port {nodePort}: the cluster had already given node port {taken} to another Service":
    "SFTP est publié sur le port de nœud {nodePort} : le cluster avait déjà donné le port de nœud {taken} à un autre Service",
  "back to the template's":
    "retour à celle du modèle",
  "waiting for {lines} in the console, for up to {minutes} min":
    "en attente de {lines} dans la console, pendant {minutes} min au plus",
  "the template's startup line is invalid, so the server is not checked for it":
    "la ligne de démarrage du modèle est invalide, le serveur n’est donc pas contrôlé",
  "the console never showed {lines} within {minutes} min of starting; the template's startup line may be out of date":
    "la console n’a jamais affiché {lines} dans les {minutes} min du démarrage ; la ligne de démarrage du modèle n’est peut-être plus à jour",
  "the console did not show {lines} when this server last started, so it is not waited for this time; the template's startup line may be out of date":
    "la console n’a pas affiché {lines} au dernier démarrage de ce serveur, on ne l’attend donc pas cette fois ; la ligne de démarrage du modèle n’est peut-être plus à jour",
  "this server's game could not be stopped and may still be running; the controller retries and logs why":
    "le jeu de ce serveur n’a pas pu être arrêté et tourne peut-être encore ; le contrôleur réessaie et en écrit la raison dans ses logs",
  "Kubernetes refused to stop this server's game, which may still be running":
    "Kubernetes a refusé d’arrêter le jeu de ce serveur, qui tourne peut-être encore",
  "the bucket does not exist: create it on the object store, or correct its name in the backup settings":
    "le bucket n’existe pas : créez-le sur le stockage objet, ou corrigez son nom dans les réglages des sauvegardes",
  "the backup job does not trust the object store's TLS certificate":
    "la sauvegarde ne fait pas confiance au certificat TLS du stockage objet",
  "the object store refused the backup keys: check the access key and secret key in the backup settings":
    "le stockage objet a refusé les clés de sauvegarde : vérifiez la clé d’accès et la clé secrète dans les réglages des sauvegardes",
  "the object store's name does not resolve from the cluster: check the endpoint in the backup settings":
    "le nom du stockage objet n’est pas résolu depuis le cluster : vérifiez l’adresse dans les réglages des sauvegardes",
  "the object store answers in plain HTTP while the backup settings ask for TLS":
    "le stockage objet répond en HTTP simple alors que les réglages des sauvegardes demandent TLS",
  "the object store refused the connection: it is not running, or the backup settings give the wrong address or port":
    "le stockage objet a refusé la connexion : il ne tourne pas, ou les réglages des sauvegardes donnent une mauvaise adresse ou un mauvais port",
  "the object store did not answer: a firewall or a network policy between the cluster and it may drop the traffic, or the backup settings give the wrong address":
    "le stockage objet n’a pas répondu : un pare-feu ou une network policy entre le cluster et lui bloque peut-être le trafic, ou les réglages des sauvegardes donnent une mauvaise adresse",
  "the backup was deleted before it finished":
    "la sauvegarde a été supprimée avant d’être finie",
  "the backup failed":
    "la sauvegarde a échoué",
  "the backup had not finished after {hours} h":
    "la sauvegarde n’était pas finie au bout de {hours} h",
  "error":
    "erreur",
  "ok":
    "ok",
  "error: server unavailable":
    "erreur : serveur indisponible",
  "skipped (server suspended)":
    "passée (serveur suspendu)",
  "skipped (the server is being transferred to another cluster)":
    "passée (le serveur est en cours de transfert vers un autre cluster)",
  "error: unknown action":
    "erreur : action inconnue",
  "{template} (copy of {source})":
    "{template} (copie de {source})",
  "{template} (replaced version {version})":
    "{template} (remplace la version {version})",
  "its template was updated (version {version}): the server takes it at its next restart":
    "son modèle a été mis à jour (version {version}) : le serveur le prendra à son prochain redémarrage",
  "the record of its backup was lost":
    "la trace de sa sauvegarde a été perdue",
  "cancellation requested":
    "annulation demandée",
  "transfer cancelled":
    "transfert annulé",
  "cancelling":
    "annulation en cours",
  "transfer to cluster {cluster} complete":
    "transfert vers le cluster {cluster} terminé",
  "the old copy on cluster {cluster} is gone":
    "l'ancienne copie sur le cluster {cluster} a disparu",
  "the old copy on cluster {cluster} could not be deleted yet; it is stopped, and the controller goes on trying":
    "l'ancienne copie sur le cluster {cluster} n'a pas encore pu être supprimée ; elle est arrêtée, et le contrôleur continue d'essayer",
  "the copy of this server that an earlier transfer left on that cluster is not deleted yet":
    "la copie de ce serveur laissée sur ce cluster par un transfert précédent n'est pas encore supprimée",
  "to cluster {cluster}":
    "vers le cluster {cluster}",
  "the restore failed":
    "la restauration a échoué",
  "the record of its restore was lost":
    "la trace de sa restauration a été perdue",
  "both are the same cluster, registered twice":
    "les deux sont le même cluster, enregistré deux fois",
  "{username} (invitation to {email})":
    "{username} (invitation à {email})",
  "{username} (servers handed to {to}: {servers})":
    "{username} (serveurs repris par {to} : {servers})",
  "by a player's connection":
    "par la connexion d’un joueur",
  "account #{user}":
    "compte n° {user}",
  "backup #{backup} completed":
    "sauvegarde n° {backup} terminée",
  "new credentials":
    "nouveaux identifiants",
  "new repository password":
    "nouveau mot de passe du dépôt",
  "runner image {image}":
    "image d’exécution {image}",
  "{text} (failed, may be partly done)":
    "{text} (échec, peut-être fait en partie)",
  "{files} and {more} more":
    "{files} et {more} de plus",
  "the game exited with code {exitCode}, out of memory: give it more memory":
    "le jeu s’est arrêté avec le code {exitCode}, faute de mémoire : donnez-lui-en plus",
  "the game exited with code {exitCode}":
    "le jeu s’est arrêté avec le code {exitCode}",
  "the game ran out of memory (OOMKilled): give it more memory":
    "le jeu a manqué de mémoire (OOMKilled) : donnez-lui-en plus",
  "the game ran out of memory (OOMKilled)":
    "le jeu a manqué de mémoire (OOMKilled)",
  "the image or its tag does not exist":
    "l’image ou son tag n’existe pas",
  "the registry refused access (a private image?)":
    "le registre a refusé l’accès (image privée ?)",
  "the registry's rate limit was reached":
    "la limite de téléchargements du registre est atteinte",
  "the registry cannot be reached":
    "le registre est injoignable",
  "the image {image} for {container} cannot be downloaded; it is retried":
    "l’image {image} pour {container} ne peut pas être téléchargée ; nouvel essai en cours",
  "{file} into {database}, emptied first":
    "{file} dans {database}, vidée avant",
  "{file} into {database}":
    "{file} dans {database}",
  "{step} failed with code {exitCode} (attempt {attempt})":
    "l’étape {step} a échoué avec le code {exitCode} (essai {attempt})",
  "{step} failed with code {exitCode}":
    "l’étape {step} a échoué avec le code {exitCode}",
  "{count} of {total} server namespaces have no server in the database: {names}":
    "{count} namespaces de serveur sur {total} n’ont pas de serveur dans la base : {names}",
  "Each is deleted, volume included, after {delay} unless its server comes back.":
    "Chacun est supprimé, volume compris, au bout de {delay}, sauf si son serveur revient.",
  "Each is deleted, volume included.":
    "Chacun est supprimé, volume compris.",
  "published as {expose}, ports: {ports}":
    "publié en {expose}, ports : {ports}",
  "node ports chosen: {nodePorts}":
    "ports de nœud choisis : {nodePorts}",
  "template {from} -> {to}":
    "modèle {from} -> {to}",
  "image {from} -> {to}":
    "image {from} -> {to}",
  "image {image}":
    "image {image}",
  "files deleted":
    "fichiers supprimés",
  "files kept":
    "fichiers gardés",
  "except {files}":
    "sauf {files}",
  "reset to the template's defaults: {vars}": "remis aux valeurs par défaut du modèle : {vars}",
  "its own startup command dropped":
    "sa commande de démarrage propre abandonnée",
  "restored backup #{backup}":
    "sauvegarde n° {backup} restaurée",
  "from #{backup}, with its databases":
    "depuis la n° {backup}, avec ses bases",
  "from #{backup}":
    "depuis la n° {backup}",
  "crashed (restarts: {restarts})":
    "a planté (redémarrages : {restarts})",
  "crashed":
    "a planté",
  "turned on":
    "activé",
  "turned off":
    "désactivé",
  "administrators":
    "administrateurs",
  "everyone":
    "tout le monde",
  "with {databases}":
    "avec {databases}",
  "chain aborted":
    "suite abandonnée",
};
