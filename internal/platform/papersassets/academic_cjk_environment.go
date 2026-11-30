package papersassets

// AcademicCJKEnvironment pins the locally built and normalized CJK candidate.
// Production still requires the separate signed release and operator opt-in.
func AcademicCJKEnvironment() Environment {
	return Environment{
		Version:       3,
		Name:          "texlive-2026-academic-cjk-20261125",
		ImageDigest:   "sha256:29321d21d7d552a72ac460004360d4a7c267c6d99f6b323d3ce951694755cf58",
		ArchiveDigest: "sha256:296eb07895af549c3258ade69e8c2e1e1f55181606f832680ccb7bdc1fa9beac",
		RunscRelease:  "20261019.0",
	}
}

// AcademicCJKFandolEnvironment pins the separate font-only candidate. It
// does not replace the original CJK environment or select a production
// release. A signed release and the explicit engine opt-ins remain required.
func AcademicCJKFandolEnvironment() Environment {
	return Environment{
		Version:       3,
		Name:          "texlive-2026-academic-cjk-fandol-20261130",
		ImageDigest:   "sha256:894f030944fd8c93fa410445960a57ba0325485a62d3902b3ea72ef52a9a0873",
		ArchiveDigest: "sha256:1cc115af192186ec58c2792e7a96ab501e6d53fe23b7923f2d1fd2cd35e38aef",
		RunscRelease:  "20261019.0",
	}
}

func (e Environment) IsAcademicCJK() bool {
	return e == AcademicCJKEnvironment() || e == AcademicCJKFandolEnvironment()
}
func (e Environment) IsAcademic() bool {
	return e == AcademicEnvironment() || e.IsAcademicCJK()
}
