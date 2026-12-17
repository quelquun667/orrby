package control

import "fmt"

// The messages of the command, in the instance's language (the answer's
// Lang) or, before any answer, in the command's own (LangFromEnv).
//
// misspell: French messages ("commandes"). gosec G101: keys such as
// "password_reset" or "secrets_reset" name the texts shown to the
// administrator; no value here is a credential (the temporary password is
// formatted in at run time and printed to the caller's terminal only).
//
//nolint:misspell,gosec // see above
var messages = map[string]map[string]string{
	"en": {
		"usage": `Usage:
  orrby                                       run the server
  orrby list                                  list the components and their state
  orrby install <name> [--config <file>|-]    add a component (settings from a file, or - for stdin)
  orrby uninstall <name> [--erase [--confirm <name>]]
                                              remove a component; its data is kept unless --erase
  orrby 2fa reset <user>                      turn off the two-step sign-in of an account and end its sessions
  orrby admin reset-password [--enable] <user>
                                              give a local account a temporary password (to change at sign-in);
                                              --enable also enables it if an administrator disabled it
  orrby secrets reset [--yes] [--recovery-key <file>]
                                              erase every saved secret and make a new key (secret.key lost);
                                              with encrypted files, give their recovery key: the files key is kept
  orrby files-key export --out <file>|-       write the recovery key of the files key (- for the standard output)
  orrby files-key import --in <file>          put the files key back from its recovery key
  orrby files-key decrypt --key <file> --in <object> --out <file>|-
                                              decrypt an object of the bucket, without Orrby (offline)
  orrby sync renew                            make every device load its calendars again (a volume put back)
  orrby admin reset-address                   clear Orrby's address saved in Administration > Security
                                              (a wrong address that refuses every change)
  orrby backup --out <file> [--passphrase-file <file>]
                                              write a backup of the whole server, encrypted with a passphrase
                                              (the file, else ORRBY_BACKUP_PASSPHRASE, else asked)
  orrby backup check --in <file> [--passphrase-file <file>]
                                              read and check a whole backup, without a server
  orrby storage status                        show the move of the storage (Administration > Storage)
  orrby storage cancel [--yes]                cancel the move of the storage: Orrby stays on the old one
The commands ask the running Orrby through <data>/run/orrby.sock; with Orrby
stopped, a change is saved and applied at the next start.
With Docker: docker exec orrby orrby list (stopped: docker compose run --rm orrby list)
`,
		"bad_usage":                "%s\nRun orrby --help for the commands.",
		"unknown_command":          "Unknown command %q.",
		"unknown_flag":             "Unknown option %q.",
		"needs_name":               "Give one component name: orrby %s <name>.",
		"no_name":                  "orrby list takes no name.",
		"flag_value":               "%s needs a value.",
		"config_install":           "--config goes with orrby install only.",
		"erase_uninstall":          "--erase goes with orrby uninstall only.",
		"confirm_erase":            "--confirm goes with --erase only.",
		"erase_needs_confirm":      "To erase without a terminal, add --confirm %s (the component's name). Nothing was changed.",
		"erase_prompt":             "This erases the data of %s: its tables, its links to files and folders, its stored secrets and its settings. The database is copied first.\nType the component's name to erase its data: ",
		"config_read":              "Cannot read the settings %s: %v",
		"config_not_object":        "The settings in %s are not a JSON object.",
		"not_running":              "Orrby is not running (nothing answers on %s). Start it, then run the command again.",
		"denied":                   "Permission denied on %s: run the command as the user Orrby runs as, or as root (with Docker: docker exec orrby orrby ...).",
		"path_too_long":            "The socket path %s is %d bytes, over the %d a Unix socket allows, so the orrby command cannot reach Orrby. Use a shorter ORRBY_DATA_DIR, or a short symbolic link to the data folder (ln -s <data folder> /srv/orrby, then ORRBY_DATA_DIR=/srv/orrby) for both Orrby and this command.",
		"unreachable":              "Cannot reach Orrby on %s: %v",
		"no_answer":                "Orrby closed the connection without answering (see its log).",
		"other_version":            "This orrby command does not match the running Orrby (protocol %d, it speaks %d): use the orrby of the running version.",
		"forbidden":                "Orrby refuses commands from uid %d: run the command as the user Orrby runs as, or as root (with Docker: docker exec orrby orrby ...).",
		"busy":                     "Another orrby command is running. Try again when it is done. Nothing was changed.",
		"addon_busy":               "Another change of the components is running (from the page or a command). Try again when it is done. Nothing was changed.",
		"not_found":                "No component %q in this build: orrby list shows them. Nothing was changed.",
		"confirm_mismatch":         "The name typed is not %s: its data was not erased. Nothing was changed.",
		"no_data":                  "%s has no data to erase: it was never added, or its data is erased already. Nothing was changed.",
		"changed":                  "%s was added or removed since its data was counted (from the page or another command): its data was not erased. Nothing was changed. Run the command again to see what the erase deletes now.",
		"unknown_tables":           "The database holds tables named like those of %s that it does not own (left by another version of it, or made by hand): the server log names them. Nothing was changed or erased. Remove it with its data kept for now; to erase it, those tables have to go first, with Orrby stopped and the database backed up.",
		"not_configurable":         "%s has no settings: run the command without --config. Nothing was changed.",
		"config_unsupported":       "The settings of %s cannot be given by the command yet. Nothing was changed.",
		"failed":                   "The change stopped at %q, which failed (see the server log).",
		"failed_nothing":           " Nothing was done before it.",
		"failed_done":              " Done before it: %s.",
		"failed_not_run":           " Not run: %s.",
		"failed_backup":            " The database was copied first to <data>/backups/%s.",
		"refused":                  "Orrby refused the command: %s",
		"none":                     "No component in this build.",
		"col_id":                   "COMPONENT",
		"col_version":              "VERSION",
		"col_state":                "STATE",
		"state_":                   "not added",
		"state_added":              "added",
		"state_waiting_tools":      "added, waiting for the Tools container",
		"state_error":              "in error: %s",
		"state_removed":            "removed, data kept",
		"installed":                "%s added.",
		"two_factor_usage":         "Write: orrby 2fa reset <user>.",
		"password_reset_usage":     "Write: orrby admin reset-password <user>, with --enable for an account an administrator disabled.",
		"password_reset_enabled":   "%s was disabled by an administrator: it is enabled again.",
		"user_disabled":            "%s was disabled by an administrator. Nothing was changed. To enable it again with a temporary password: orrby admin reset-password --enable %s",
		"password_reset":           "Temporary password of %s (shown once, to change at the next sign-in): %s\nTheir sessions and API tokens have ended.",
		"user_not_local":           "%s signs in through the directory or single sign-on: its password is changed there. Nothing was changed.",
		"secrets_reset_usage":      "Write: orrby secrets reset [--yes] [--recovery-key <file>].",
		"files_key_kept":           "The files key was kept.",
		"files_key_usage":          "Write: orrby files-key export --out <file>|-, orrby files-key import --in <file>, or orrby files-key decrypt --key <file> --in <object> --out <file>|-.",
		"files_key_exported":       "Wrote the recovery key (id %s) to %s. Keep it away from this server.",
		"files_key_imported":       "Imported the files key (id %s).",
		"files_key_none":           "No files key was made: there is nothing to export.",
		"files_key_locked":         "The files key is locked: put secret.key back, or import the recovery key.",
		"files_key_import_locked":  "The secrets store is locked (secret.key lost). Reset the secrets with this key: orrby secrets reset --recovery-key <file>",
		"file_exists":              "%s exists already: give a new file. Nothing was written.",
		"write_failed":             "Cannot write %s: %v",
		"read_failed":              "Cannot read %s: %v",
		"decrypt_failed":           "This object was not encrypted with this key, or it is damaged. Nothing was written.",
		"decrypt_failed_stdout":    "This object was not encrypted with this key, or it is damaged. What was already written to the standard output is incomplete.",
		"files_encrypted":          "Files are encrypted: erasing the secrets would make them unreadable. Give their recovery key: orrby secrets reset --recovery-key <file>. Nothing was erased.",
		"recovery_key_invalid":     "This file holds no recovery key, or it is mistyped. Nothing was changed.",
		"recovery_key_mismatch":    "This recovery key is not the files key in use. Nothing was changed.",
		"recovery_key_unreadable":  "Cannot read the recovery key file %s: %v",
		"storage_usage":            "Write: orrby storage status, or orrby storage cancel [--yes].",
		"storage_move_none":        "No storage move to cancel. Nothing was changed.",
		"storage_move_bad_state":   "The storage move has switched already: it cannot be cancelled. Nothing was changed.",
		"storage_move_running":     "A storage move is running (or an old S3 storage is kept, for a reset of the secrets): try again once it is over. Nothing was changed.",
		"sync_renew_usage":         "Write: orrby sync renew.",
		"address_reset_usage":      "Write: orrby admin reset-address, with nothing after it.",
		"address_reset":            "Orrby's saved address (%s) is cleared: Orrby accepts any address again.",
		"address_reset_none":       "No address was saved.",
		"address_reset_env":        "ORRBY_BASE_URL (%s) is still set and wins: remove it from the Compose file and restart Orrby.",
		"sync_renewed":             "Done: every phone and computer that syncs its calendars loads them again at its next sync.",
		"backup_usage":             "Write: orrby backup --out <file> [--passphrase-file <file> | --no-passphrase], or orrby backup check --in <file> [--passphrase-file <file>].",
		"secrets_reset_needs_yes":  "This erases every saved secret (S3 keys, directory and SSO secrets). Add --yes to confirm.",
		"secrets_reset_prompt":     "Every saved secret (S3 keys, directory and SSO secrets) will be erased and must be entered again. Type reset to go on: ",
		"secrets_reset_cancelled":  "Nothing was erased.",
		"secrets_reset":            "Every secret was erased and a new key made; enter them again in Administration. Copy of the database taken first: %s",
		"two_factor_reset":         "Two-step sign-in is off for %s, and their sessions have ended: they sign in with their password, then can turn it on again from their account.",
		"user_not_found":           "No user %q. Nothing was changed.",
		"two_factor_off":           "Two-step sign-in is already off for %s. Nothing was changed.",
		"installed_waiting":        "%s added; it waits for the Tools container: docker compose --profile outils up -d",
		"installed_error":          "%s added, but it is in error: %s",
		"removed_kept":             "%s removed; its data is kept: orrby install %s brings it back.",
		"removed_erased":           "%s removed and its data erased. The database was copied first into <data>/backups/ (the server log names the file).",
		"state_after":              "%s: %s.",
		"saved_pending":            "Orrby is not running: the change is saved and will be applied at the next start.",
		"erase_after_install":      "%s waits to be added at the next start: its erase cannot be saved for that same start. Start Orrby, then run the command again. Nothing was saved.",
		"starting":                 "Orrby is starting and applies the changes saved while it was stopped: run the command again in a moment. Nothing was changed.",
		"no_socket":                "Orrby is running, but its control socket %s does not answer (its log says why: \"control socket not started\"). Nothing was saved or changed.",
		"config_stopped":           "Orrby is not running: settings can only be given to a running Orrby. Nothing was saved.",
		"pending_forbidden":        "Only the user Orrby runs as (uid %d, the owner of %s) or root can save a change for the next start; this command runs as uid %d. Nothing was saved.",
		"pending_unreadable":       "The changes already saved in %s cannot be read (%v): Orrby sets that file aside at its next start. Nothing was saved.",
		"pending_full":             "%d changes are already saved for the next start: start Orrby first. Nothing was saved.",
		"pending_failed":           "Cannot save the change in %s: %v. Nothing was saved.",
		"pending_unreadable_list":  "The changes saved for the next start in %s cannot be read (%v): Orrby sets that file aside at its next start.",
		"list_stopped":             "Orrby is not running: the states below are those its database kept.",
		"list_read":                "Cannot read Orrby's database: %v",
		"pending_header":           "Saved for the next start:",
		"pending_row":              "  orrby %s (uid %d, %s)",
		"impact_header":            "Erasing %s deletes:",
		"impact_count":             "  %s: %d",
		"impact_none":              "Erasing %s deletes nothing that is counted: it holds no data.",
		"impact_links":             "links to files and folders",
		"impact_secrets":           "stored secrets",
		"impact_stopped":           "Orrby is not running: what the erase deletes will be counted when it starts, and the erase applied then.",
		"impact_warning_required":  "Components that require it will be put in error.",
		"impact_warning_tasks":     "Its background tasks will stop.",
		"impact_warning_uncounted": "Its own data could not be counted (see the server log).",
	},
	"fr": {
		"usage": `Utilisation :
  orrby                                       lance le serveur
  orrby list                                  liste les composants et leur état
  orrby install <nom> [--config <fichier>|-]  ajoute un composant (réglages dans un fichier, ou - pour l'entrée standard)
  orrby 2fa reset <utilisateur>               désactive la validation en deux étapes d'un compte et ferme ses sessions
  orrby admin reset-password [--enable] <utilisateur>
                                              donne un mot de passe temporaire à un compte local (à changer à la connexion) ;
                                              --enable le réactive aussi si un administrateur l'a désactivé
  orrby secrets reset [--yes] [--recovery-key <fichier>]
                                              efface tous les secrets enregistrés et crée une nouvelle clé (secret.key perdue) ;
                                              avec des fichiers chiffrés, donnez leur clé de secours : la clé des fichiers est gardée
  orrby files-key export --out <fichier>|-    écrit la clé de secours de la clé des fichiers (- pour la sortie standard)
  orrby files-key import --in <fichier>       remet la clé des fichiers depuis sa clé de secours
  orrby files-key decrypt --key <fichier> --in <objet> --out <fichier>|-
                                              déchiffre un objet du compartiment, sans Orrby (hors ligne)
  orrby sync renew                            fait recharger leurs calendriers à tous les appareils (un volume remis)
  orrby admin reset-address                   efface l'adresse d'Orrby enregistrée dans Administration > Sécurité
                                              (une adresse fausse qui refuse toute modification)
  orrby backup --out <fichier> [--passphrase-file <fichier>]
                                              écrit une sauvegarde du serveur entier, chiffrée par une phrase de passe
                                              (le fichier, sinon ORRBY_BACKUP_PASSPHRASE, sinon demandée)
  orrby backup check --in <fichier> [--passphrase-file <fichier>]
                                              lit et vérifie toute une sauvegarde, sans serveur
  orrby storage status                        montre le changement de stockage (Administration > Stockage)
  orrby storage cancel [--yes]                annule le changement de stockage : Orrby reste sur l’ancien
  orrby uninstall <nom> [--erase [--confirm <nom>]]
                                              retire un composant ; ses données sont gardées, sauf avec --erase
Les commandes passent par l'Orrby en marche, par <data>/run/orrby.sock ; Orrby
arrêté, une modification est enregistrée et appliquée au prochain démarrage.
Avec Docker : docker exec orrby orrby list (arrêté : docker compose run --rm orrby list)
`,
		"bad_usage":                "%s\nLancez orrby --help pour les commandes.",
		"unknown_command":          "Commande inconnue : %q.",
		"unknown_flag":             "Option inconnue : %q.",
		"needs_name":               "Donnez un nom de composant : orrby %s <nom>.",
		"no_name":                  "orrby list ne prend pas de nom.",
		"flag_value":               "%s demande une valeur.",
		"config_install":           "--config va seulement avec orrby install.",
		"erase_uninstall":          "--erase va seulement avec orrby uninstall.",
		"confirm_erase":            "--confirm va seulement avec --erase.",
		"erase_needs_confirm":      "Pour effacer sans terminal, ajoutez --confirm %s (le nom du composant). Rien n'a été modifié.",
		"erase_prompt":             "Ceci efface les données de %s : ses tables, ses liens vers des fichiers et des dossiers, ses secrets et ses réglages. La base est d'abord copiée.\nTapez le nom du composant pour effacer ses données : ",
		"config_read":              "Impossible de lire les réglages %s : %v",
		"config_not_object":        "Les réglages de %s ne sont pas un objet JSON.",
		"not_running":              "Orrby n'est pas en marche (rien ne répond sur %s). Démarrez-le, puis relancez la commande.",
		"denied":                   "Accès refusé à %s : lancez la commande avec l'utilisateur d'Orrby, ou en root (avec Docker : docker exec orrby orrby ...).",
		"path_too_long":            "Le chemin de la socket %s fait %d octets, plus que les %d d'une socket Unix : la commande orrby ne peut pas joindre Orrby. Prenez un ORRBY_DATA_DIR plus court, ou un lien symbolique court vers le dossier de données (ln -s <dossier de données> /srv/orrby, puis ORRBY_DATA_DIR=/srv/orrby) pour Orrby comme pour cette commande.",
		"unreachable":              "Impossible de joindre Orrby sur %s : %v",
		"no_answer":                "Orrby a fermé la connexion sans répondre (voir son journal).",
		"other_version":            "Cette commande orrby ne correspond pas à l'Orrby en marche (protocole %d, il parle le %d) : prenez l'orrby de la version en marche.",
		"forbidden":                "Orrby refuse les commandes de l'uid %d : lancez la commande avec l'utilisateur d'Orrby, ou en root (avec Docker : docker exec orrby orrby ...).",
		"busy":                     "Une autre commande orrby est en cours. Réessayez quand elle sera finie. Rien n'a été modifié.",
		"addon_busy":               "Une autre modification des composants est en cours (depuis la page ou une commande). Réessayez quand elle sera finie. Rien n'a été modifié.",
		"not_found":                "Aucun composant « %s » dans cette version : orrby list les montre. Rien n'a été modifié.",
		"confirm_mismatch":         "Le nom tapé n'est pas %s : ses données n'ont pas été effacées. Rien n'a été modifié.",
		"no_data":                  "%s n'a pas de données à effacer : il n'a jamais été ajouté, ou ses données sont déjà effacées. Rien n'a été modifié.",
		"changed":                  "%s a été ajouté ou retiré depuis le décompte de ses données (depuis la page ou une autre commande) : ses données n'ont pas été effacées. Rien n'a été modifié. Relancez la commande pour voir ce que l'effacement supprime maintenant.",
		"unknown_tables":           "La base contient des tables nommées comme celles de %s qui ne lui appartiennent pas (laissées par une autre version, ou faites à la main) : le journal du serveur les nomme. Rien n'a été modifié ni effacé. Retirez-le en gardant ses données pour l'instant ; pour l'effacer, il faut d'abord retirer ces tables, Orrby arrêté et la base sauvegardée.",
		"not_configurable":         "%s n'a pas de réglages : lancez la commande sans --config. Rien n'a été modifié.",
		"config_unsupported":       "Les réglages de %s ne se donnent pas encore par la commande. Rien n'a été modifié.",
		"failed":                   "La modification s'est arrêtée à « %s », qui a échoué (voir le journal du serveur).",
		"failed_nothing":           " Rien n'a été fait avant.",
		"failed_done":              " Fait avant : %s.",
		"failed_not_run":           " Pas lancé : %s.",
		"failed_backup":            " La base a d'abord été copiée dans <data>/backups/%s.",
		"refused":                  "Orrby a refusé la commande : %s",
		"none":                     "Aucun composant dans cette version d'Orrby.",
		"col_id":                   "COMPOSANT",
		"col_version":              "VERSION",
		"col_state":                "ÉTAT",
		"state_":                   "non ajouté",
		"state_added":              "ajouté",
		"state_waiting_tools":      "ajouté, attend le conteneur Outils",
		"state_error":              "en erreur : %s",
		"state_removed":            "retiré, données gardées",
		"installed":                "%s ajouté.",
		"two_factor_usage":         "Écrivez : orrby 2fa reset <utilisateur>.",
		"password_reset_usage":     "Écrivez : orrby admin reset-password <utilisateur>, avec --enable pour un compte désactivé par un administrateur.",
		"password_reset_enabled":   "%s avait été désactivé par un administrateur : il est réactivé.",
		"user_disabled":            "%s a été désactivé par un administrateur. Rien n'a été modifié. Pour le réactiver avec un mot de passe temporaire : orrby admin reset-password --enable %s",
		"password_reset":           "Mot de passe temporaire de %s (affiché une seule fois, à changer à la prochaine connexion) : %s\nSes sessions et ses jetons d'API sont fermés.",
		"user_not_local":           "%s se connecte par l'annuaire ou la connexion unique : son mot de passe se change là-bas. Rien n'a été modifié.",
		"secrets_reset_usage":      "Écrivez : orrby secrets reset [--yes] [--recovery-key <fichier>].",
		"files_key_kept":           "La clé des fichiers a été gardée.",
		"files_key_usage":          "Écrivez : orrby files-key export --out <fichier>|-, orrby files-key import --in <fichier>, ou orrby files-key decrypt --key <fichier> --in <objet> --out <fichier>|-.",
		"files_key_exported":       "Clé de secours (id %s) écrite dans %s. Gardez-la loin de ce serveur.",
		"files_key_imported":       "Clé des fichiers importée (id %s).",
		"files_key_none":           "Aucune clé des fichiers n’a été créée : il n’y a rien à exporter.",
		"files_key_locked":         "La clé des fichiers est verrouillée : remettez secret.key, ou importez la clé de secours.",
		"files_key_import_locked":  "Le coffre des secrets est verrouillé (secret.key perdue). Réinitialisez les secrets avec cette clé : orrby secrets reset --recovery-key <fichier>",
		"file_exists":              "%s existe déjà : donnez un nouveau fichier. Rien n’a été écrit.",
		"write_failed":             "Impossible d’écrire %s : %v",
		"read_failed":              "Impossible de lire %s : %v",
		"decrypt_failed":           "Cet objet n’a pas été chiffré avec cette clé, ou il est abîmé. Rien n’a été écrit.",
		"decrypt_failed_stdout":    "Cet objet n’a pas été chiffré avec cette clé, ou il est abîmé. Ce qui a déjà été écrit sur la sortie standard est incomplet.",
		"files_encrypted":          "Des fichiers sont chiffrés : effacer les secrets les rendrait illisibles. Donnez leur clé de secours : orrby secrets reset --recovery-key <fichier>. Rien n’a été effacé.",
		"recovery_key_invalid":     "Ce fichier ne contient pas de clé de secours, ou elle est mal recopiée. Rien n’a été changé.",
		"recovery_key_mismatch":    "Cette clé de secours n’est pas la clé des fichiers en service. Rien n’a été changé.",
		"recovery_key_unreadable":  "Impossible de lire le fichier de la clé de secours %s : %v",
		"storage_usage":            "Écrivez : orrby storage status, ou orrby storage cancel [--yes].",
		"storage_move_none":        "Aucun changement de stockage à annuler. Rien n’a été changé.",
		"storage_move_bad_state":   "Le changement de stockage a déjà basculé : il ne s’annule plus. Rien n’a été changé.",
		"storage_move_running":     "Un changement de stockage est en cours (ou un ancien stockage S3 est gardé, pour une réinitialisation des secrets) : réessayez quand il sera fini. Rien n’a été changé.",
		"sync_renew_usage":         "Écrivez : orrby sync renew.",
		"address_reset_usage":      "Écrivez : orrby admin reset-address, sans rien après.",
		"address_reset":            "L'adresse enregistrée d'Orrby (%s) est effacée : Orrby accepte de nouveau toute adresse.",
		"address_reset_none":       "Aucune adresse n'était enregistrée.",
		"address_reset_env":        "ORRBY_BASE_URL (%s) est toujours réglée et l'emporte : retirez-la du fichier Compose et redémarrez Orrby.",
		"sync_renewed":             "C'est fait : chaque téléphone et ordinateur qui synchronise ses calendriers les recharge à sa prochaine synchronisation.",
		"backup_usage":             "Écrivez : orrby backup --out <fichier> [--passphrase-file <fichier> | --no-passphrase], ou orrby backup check --in <fichier> [--passphrase-file <fichier>].",
		"secrets_reset_needs_yes":  "Cela efface tous les secrets enregistrés (clés S3, secrets de l'annuaire et du SSO). Ajoutez --yes pour confirmer.",
		"secrets_reset_prompt":     "Tous les secrets enregistrés (clés S3, secrets de l'annuaire et du SSO) seront effacés et devront être saisis à nouveau. Tapez reset pour continuer : ",
		"secrets_reset_cancelled":  "Rien n'a été effacé.",
		"secrets_reset":            "Tous les secrets sont effacés et une nouvelle clé est créée ; saisissez-les à nouveau dans Administration. Copie de la base prise avant : %s",
		"two_factor_reset":         "La validation en deux étapes est désactivée pour %s, et ses sessions sont fermées : la personne se connecte avec son mot de passe, puis peut la réactiver depuis son compte.",
		"user_not_found":           "Aucun utilisateur « %s ». Rien n'a été modifié.",
		"two_factor_off":           "La validation en deux étapes est déjà désactivée pour %s. Rien n'a été modifié.",
		"installed_waiting":        "%s ajouté ; il attend le conteneur Outils : docker compose --profile outils up -d",
		"installed_error":          "%s ajouté, mais en erreur : %s",
		"removed_kept":             "%s retiré ; ses données sont gardées : orrby install %s les ramène.",
		"removed_erased":           "%s retiré et ses données effacées. La base a d'abord été copiée dans <data>/backups/ (le journal du serveur donne le nom du fichier).",
		"state_after":              "%s : %s.",
		"saved_pending":            "Orrby n'est pas en marche : la modification est enregistrée et sera appliquée au prochain démarrage.",
		"erase_after_install":      "%s attend d'être ajouté au prochain démarrage : son effacement ne peut pas être gardé pour ce même démarrage. Démarrez Orrby, puis relancez la commande. Rien n'a été enregistré.",
		"starting":                 "Orrby démarre et applique les modifications enregistrées pendant son arrêt : relancez la commande dans un instant. Rien n'a été modifié.",
		"no_socket":                "Orrby est en marche, mais sa socket de contrôle %s ne répond pas (son journal dit pourquoi : « control socket not started »). Rien n'a été enregistré ni modifié.",
		"config_stopped":           "Orrby n'est pas en marche : des réglages ne se donnent qu'à un Orrby en marche. Rien n'a été enregistré.",
		"pending_forbidden":        "Seuls l'utilisateur d'Orrby (uid %d, le propriétaire de %s) et root peuvent enregistrer une modification pour le prochain démarrage ; cette commande tourne avec l'uid %d. Rien n'a été enregistré.",
		"pending_unreadable":       "Les modifications déjà enregistrées dans %s sont illisibles (%v) : Orrby met ce fichier de côté à son prochain démarrage. Rien n'a été enregistré.",
		"pending_full":             "%d modifications sont déjà enregistrées pour le prochain démarrage : démarrez d'abord Orrby. Rien n'a été enregistré.",
		"pending_failed":           "Impossible d'enregistrer la modification dans %s : %v. Rien n'a été enregistré.",
		"pending_unreadable_list":  "Les modifications enregistrées pour le prochain démarrage dans %s sont illisibles (%v) : Orrby met ce fichier de côté à son prochain démarrage.",
		"list_stopped":             "Orrby n'est pas en marche : voici les états gardés par sa base.",
		"list_read":                "Impossible de lire la base d'Orrby : %v",
		"pending_header":           "Enregistré pour le prochain démarrage :",
		"pending_row":              "  orrby %s (uid %d, %s)",
		"impact_header":            "Effacer %s supprime :",
		"impact_count":             "  %s : %d",
		"impact_none":              "Effacer %s ne supprime rien de compté : il n'a pas de données.",
		"impact_links":             "liens vers des fichiers et des dossiers",
		"impact_secrets":           "secrets enregistrés",
		"impact_stopped":           "Orrby n'est pas en marche : ce que l'effacement supprime sera compté à son démarrage, et l'effacement appliqué à ce moment-là.",
		"impact_warning_required":  "Les composants qui en dépendent seront mis en erreur.",
		"impact_warning_tasks":     "Ses tâches de fond s'arrêteront.",
		"impact_warning_uncounted": "Ses propres données n'ont pas pu être comptées (voir le journal du serveur).",
	},
}

// msg is the message key in lang (English for another language).
func msg(lang, key string, args ...any) string {
	m, ok := messages[lang]
	if !ok {
		m = messages["en"]
	}
	s, ok := m[key]
	if !ok {
		s = messages["en"][key]
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}
