# Installations- und Update-Vertrag

- Windows-Installer legen im Programmverzeichnis den Unterordner `Update` an.
- Automatische und manuelle Updatesuche berücksichtigen dort abgelegte ZIP-Pakete. Die Installation nutzt denselben Prüf-, Neustart- und Rückrollpfad wie Online-Updates.
- Bei Spherelay heißt das Paket `Spherelay-<Version>-Windows-x64-Update.zip` und enthält im Stamm `Spherelay-<Version>-Windows-x64.exe` sowie bei signierten Paketen `spherelay-update.json`. Signierte ZIPs benötigen keinen GitHub-Zugriff. Für öffentliche Pakete ohne lokale Signatur prüft Spherelay die Programmdatei anhand der stabilen GitHub-Release-Metadaten.
- `installer/build.ps1 -LocalUpdateOnly` erstellt Programmdatei und signiertes ZIP ohne NSIS. Es verwendet den nicht exportierbaren Windows-CNG-Schlüssel `SpherelayLocalReleaseSigningV1` des dafür eingerichteten Windows-Kontos. Der private Schlüssel gehört weder in das Repository noch in ein Update-Paket.
