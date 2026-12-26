package server

import "github.com/kryptokrates/nektar/internal/server/fastlane"

type KeyShape = fastlane.KeyShape

const (
	KeyShapeEmpty         = fastlane.KeyShapeEmpty
	KeyShapeCompressedPub = fastlane.KeyShapeCompressedPub
	KeyShapePrivateHex    = fastlane.KeyShapePrivateHex
	KeyShapeWIF           = fastlane.KeyShapeWIF
	KeyShapeAddress       = fastlane.KeyShapeAddress
	KeyShapeUncompressed  = fastlane.KeyShapeUncompressed
	KeyShapeInvalid       = fastlane.KeyShapeInvalid
)

func ClassifyKeyValue(v string) KeyShape                { return fastlane.ClassifyKeyValue(v) }
func KeyShapeProblem(envName string, s KeyShape) string { return fastlane.KeyShapeProblem(envName, s) }
func OperatorKeyEnvProblems() []string                  { return fastlane.OperatorKeyEnvProblems() }
func ValidateOperatorKeyEnv() error                     { return fastlane.ValidateOperatorKeyEnv() }
