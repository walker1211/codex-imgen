$ErrorActionPreference = 'Stop'
if (-not $IsWindows) {
    throw 'Run this suite on Windows with PowerShell 7.'
}

# go test -run exits successfully even when no tests match. Require a pass
# for each case on every run, including the tests that need NTFS hard links.
$required = @(
    'TestWindowsDatabaseLockAcrossProcesses'
    'TestOnlyOneServiceCanOwnDatabase'
    'TestCloseOrdersProcessLaunchBeforeOwnerRelease'
    'TestWindowsReferenceLocksAcrossDirectories'
    'TestWindowsCleanupGuardsVerifiedHandle'
    'TestWindowsLocalFileURI'
    'TestWindowsCodexDriveCase'
    'TestWindowsThreadAliases'
    'TestFileURIDriveEncoding'
    'TestFileURIRoundTrip'
    'TestFileURIRejectsUnsafePaths'
    'TestCodexFileURI/saved_and_thread'
    'TestCodexFileURI/thread_only'
    'TestCodexFileURI/recovery'
    'TestCodexFileURI/wrong_thread'
    'TestCodexFileURI/wrong_file'
    'TestImagesAPIRequestedFormatDiffers/png'
    'TestImagesAPIRequestedFormatDiffers/jpeg'
    'TestImagesAPIRequestedFormatDiffers/webp'
    'TestCleanupOnlyVerifiedFile'
    'TestCleanupCannotDeleteReplacementForEmptyDirectory'
    'TestCleanupDirectoryIdentitySurvivesNameReuse'
    'TestBuiltinCodexProtectsCurrentAndConcurrentBatches'
    'TestConcurrentReferenceUsersReleaseIndependently'
    'TestReferenceSurvivesDifferentDeliveryDirectory/same'
    'TestReferenceSurvivesDifferentDeliveryDirectory/other'
    'TestReferenceSurvivesDifferentDeliveryDirectory/disabled'
    'TestImagesAPIProtectsManagedInputAcrossCalls/sync'
    'TestImagesAPIProtectsManagedInputAcrossCalls/service'
    'TestSourceCleanupRespectsOtherReader'
    'TestRetentionPreservesModifiedDelivery/replace'
    'TestRetentionPreservesModifiedDelivery/edit'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/valid'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/delivered'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/preexisting'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/case_alias'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/stale'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/multiple'
    'TestCodexNormalExitOnlyUsesCurrentCompletePNG/extra_file'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/valid'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/delivered'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/preexisting'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/case_alias'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/stale'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/multiple'
    'TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG/extra_file'
    'TestCodexKeepsSourceWhenVerifiedDeliveryChanges/missing'
    'TestCodexKeepsSourceWhenVerifiedDeliveryChanges/identical'
    'TestCodexKeepsSourceWhenVerifiedDeliveryChanges/edited'
    'TestCodexCleanupVerifiesThreadIdentity'
    'TestOutputDirectoryReplacedBetweenDeliveries'
    'TestOutputPublicationNeverReplacesExistingFile'
    'TestSubmitPinsLaterReferencesBeforeFirstCopy'
    'TestSubmitRollbackRemovesPartialSnapshot'
    'TestSubmitRejectionKeepsReplacedSnapshot'
    'TestSubmitRejectionKeepsSameSizeEdit'
    'TestSubmitRollbackSkipsReplacedDirectoryWithHardLink'
)

$runs = 3
$names = $required -replace '/.*$', '' | Sort-Object -Unique
$pattern = '^(' + ($names -join '|') + ')$'
$passed = @{}
go test -json -count $runs -timeout 3m -run $pattern ./internal/store ./internal/files ./internal/parser ./internal/backend ./internal/cli |
    ForEach-Object {
        $record = $_ | ConvertFrom-Json
        if ($record.Output) { Write-Host -NoNewline $record.Output }
        if ($record.Action -eq 'pass' -and $record.Test) {
            $passed[$record.Test] += 1
        }
    }
if ($LASTEXITCODE -ne 0) { throw "go test failed with exit code $LASTEXITCODE" }
foreach ($case in $required) {
    if ($passed[$case] -ne $runs) { throw "Missing, skipped or incomplete test: $case" }
}
