package domain

// MaxMedicalCategoryNameLength limits the name of a medical category.
const MaxMedicalCategoryNameLength = 200

// MedicalCategory is an entry of the admin defined list of medical
// categories a patient can be given. Categories form a tree: ParentID is the
// parent category, empty at the top level. Names are unique
// case-insensitively among the active siblings.
type MedicalCategory struct {
	ID       string
	Name     string
	ParentID string
	Meta
}
