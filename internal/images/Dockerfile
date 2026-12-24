# Never built: the list of the images Quetzal runs beside its own, in the form
# Dependabot reads and updates (.github/dependabot.yml), tag and digest together.
# internal/images hands them to the code.

# Backs up and restores (internal/backup).
FROM restic/restic:0.20.0@sha256:93999df80d4ac6cb148e82d2ef1fe6a81996f17ff535e772723538211b31555a AS restic

# New managed database hosts, and the client that dumps and loads databases.
# The release line changes by hand: see reconciler.DefaultMariaDBImage.
FROM mariadb:12.3@sha256:b34e1f2b9d369e43e98f3345357ad009bbbe05ccba97c83f1ee616b6f614d021 AS mariadb
