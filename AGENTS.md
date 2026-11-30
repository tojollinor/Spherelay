# Installations- und Update-Vertrag

- Windows-Installer legen im Programmverzeichnis den Unterordner `Update` an.
- Automatische und manuelle Updatesuche berücksichtigen dort abgelegte ZIP-Pakete. Die Installation nutzt denselben Prüf-, Neustart- und Rückrollpfad wie Online-Updates.
- Bei Spherelay heißt das Paket `Spherelay-<Version>-Windows-x64-Update.zip` und enthält im Stamm genau `Spherelay-<Version>-Windows-x64.exe`. Build und GitHub-Release liefern das ZIP zusammen mit der EXE und dem Vollinstaller.
- Spherelay akzeptiert eine neuere ZIP-Ausgabe, wenn Größe und SHA-256 der Programmdatei mit dem aktuellen stabilen GitHub-Release übereinstimmen. Der lokale Pfad spart den Online-Download der EXE. Die Abfrage der Release-Metadaten benötigt eine Internetverbindung.
