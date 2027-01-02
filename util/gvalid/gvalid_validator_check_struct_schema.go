// Copyright GoFrame Author(https://goframe.org). All Rights Reserved.
//
// This Source Code Form is subject to the terms of the MIT License.
// If a copy of the MIT was not distributed with this file,
// You can obtain one at https://github.com/gogf/gf.

// This file implements the struct validation backed by the cached type-level
// validation schema, which is used when Validator cache is enabled.

package gvalid

import (
	"context"
	"reflect"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/internal/empty"
	"github.com/gogf/gf/v2/util/gconv"
	"github.com/gogf/gf/v2/util/gmeta"
	"github.com/gogf/gf/v2/util/gutil"
)

// doCheckStructWithSchema performs struct validation through the cached type-level schema,
// which avoids the per-validation gstructs.FieldMap and gstructs.TagFields walks.
// It mirrors doCheckStruct: keep the two in sync when changing the validation logic.
func (v *Validator) doCheckStructWithSchema(ctx context.Context, object any) Error {
	var (
		errorMaps           = make(map[string]map[string]error) // Returning error.
		fieldToAliasNameMap = make(map[string]string)           // Field names to alias name map.
		resultSequenceRules = make([]fieldRule, 0)
		isEmptyData         = empty.IsEmpty(v.data)
		isEmptyAssoc        = empty.IsEmpty(v.assoc)
	)
	structValue, err := structValueOfObject(object)
	if err != nil {
		return newValidationErrorByStr(internalObjectErrRuleName, err)
	}
	schema, err := getStructSchema(structValue.Type())
	if err != nil {
		return newValidationErrorByStr(internalObjectErrRuleName, err)
	}
	// If there's no struct tag and validation rules, it does nothing and returns quickly.
	if len(schema.tagFields) == 0 && v.messages == nil && isEmptyData && isEmptyAssoc {
		return nil
	}

	var (
		inputParamMap  map[string]any
		checkValueData = v.assoc // Ready to be validated data.
	)
	if checkValueData == nil {
		checkValueData = object
	}
	var (
		checkRules    = make([]fieldRule, 0)
		nameToRuleMap = make(map[string]string) // just for internally searching index purpose.
		customMessage = make(CustomMsg)         // Custom rule error message map.
	)
	v.parseStructRules(v.rules, &checkRules, &nameToRuleMap, customMessage)
	// If there's no struct tag and validation rules, it does nothing and returns quickly.
	if len(schema.tagFields) == 0 && len(checkRules) == 0 && isEmptyData && isEmptyAssoc {
		return nil
	}
	// Input parameter map handling.
	if v.assoc == nil || !v.useAssocInsteadOfObjectAttributes {
		inputParamMap = make(map[string]any)
	} else {
		inputParamMap = gconv.Map(v.assoc)
	}
	// Checks and extends the parameters map with struct alias tag.
	if !v.useAssocInsteadOfObjectAttributes {
		for _, field := range schema.fields {
			fieldValue := materializeFieldValue(structValue, field.index).Interface()
			inputParamMap[field.key] = fieldValue
			if field.key != field.name {
				inputParamMap[field.name] = fieldValue
			}
		}
	}

	// Merge the custom validation rules with rules in struct tag.
	// The custom rules has the most high priority that can overwrite the struct tag rules.
	for i := range schema.tagFields {
		field := &schema.tagFields[i]
		var (
			isMeta    bool
			fieldName = field.name         // Attribute name.
			name      = field.parsed.field // The `name` is different from `attribute alias`, which is used for validation only.
			rule      = field.parsed.rule  // Rule string.
			msg       = field.parsed.msg   // Custom error message string.
		)
		if len(name) == 0 {
			if value, ok := fieldToAliasNameMap[fieldName]; ok {
				// It uses alias name of the attribute if its alias name tag exists.
				name = value
			} else {
				// It or else uses the attribute name directly.
				name = field.priorityName
			}
		} else {
			// It uses the alias name from validation rule.
			fieldToAliasNameMap[fieldName] = name
		}
		// It here extends the params map using alias names.
		// Note that the variable `name` might be alias name or attribute name.
		if _, ok := inputParamMap[name]; !ok {
			if !v.useAssocInsteadOfObjectAttributes {
				inputParamMap[name] = materializeFieldValue(structValue, field.index).Interface()
			} else {
				if name != fieldName {
					if foundKey, foundValue := gutil.MapPossibleItemByKey(inputParamMap, fieldName); foundKey != "" {
						inputParamMap[name] = foundValue
					}
				}
			}
		}

		if _, ok := nameToRuleMap[name]; !ok {
			if _, ok = nameToRuleMap[fieldName]; ok {
				// If there's alias name,
				// use alias name as its key and remove the field name key.
				nameToRuleMap[name] = nameToRuleMap[fieldName]
				delete(nameToRuleMap, fieldName)
				for index, checkRuleItem := range checkRules {
					if fieldName == checkRuleItem.Name {
						checkRuleItem.Name = name
						checkRules[index] = checkRuleItem
						break
					}
				}
			} else {
				nameToRuleMap[name] = rule
				if field.fieldType.Kind() == reflect.Interface {
					// The assertion result of an interface-typed field depends on the runtime value.
					if fieldValue := materializeFieldValue(structValue, field.index).Interface(); fieldValue != nil {
						_, isMeta = fieldValue.(gmeta.Meta)
					}
				} else {
					isMeta = field.isMeta
				}
				checkRules = append(checkRules, fieldRule{
					Name:      name,
					Rule:      rule,
					IsMeta:    isMeta,
					FieldKind: field.originalKind,
					FieldType: field.fieldType,
				})
			}
		} else {
			// The input rules can overwrite the rules in struct tag.
			continue
		}
		addCustomMessageFromTagValue(customMessage, name, rule, msg)
	}

	v.mergeStructCustomMessages(customMessage, fieldToAliasNameMap)

	// It checks the struct recursively if its attribute is a struct/struct slice.
	for _, field := range schema.fields {
		// The field type implements iNoValidation interface.
		if field.noValidationType {
			continue
		}
		if field.fieldType.Kind() == reflect.Interface {
			// The assertion result of an interface-typed field depends on the runtime value.
			if _, ok := materializeFieldValue(structValue, field.index).Interface().(iNoValidation); ok {
				continue
			}
		}
		// No validation field tag check.
		if field.noValidationTag {
			continue
		}
		if field.embedded {
			// The attributes of embedded struct are considered as direct attributes of its parent struct.
			if err = v.doCheckStruct(ctx, materializeFieldValue(structValue, field.index)); err != nil {
				// It merges the errors into single error map.
				for k, m := range err.(*validationError).errors {
					errorMaps[k] = m
				}
			}
		} else {
			// The `aliasTag` is the alias name of field.Name().
			// Eg, value from struct tag `p`.
			if field.aliasTag != "" {
				fieldToAliasNameMap[field.name] = field.aliasTag
			}
			switch field.originalKind {
			case reflect.Map, reflect.Struct, reflect.Slice, reflect.Array:
				// Recursively check attribute slice/map.
				value := getPossibleValueFromMap(
					inputParamMap, field.name, fieldToAliasNameMap[field.name],
				)
				if empty.IsNil(value) {
					switch field.fieldType.Kind() {
					case reflect.Map, reflect.Pointer, reflect.Slice, reflect.Array:
						// Nothing to do.
						continue
					default:
					}
				}
				v.doCheckValueRecursively(ctx, doCheckValueRecursivelyInput{
					Value:               value,
					Kind:                field.originalKind,
					Type:                field.fieldType,
					ErrorMaps:           errorMaps,
					ResultSequenceRules: &resultSequenceRules,
				})
			default:
			}
		}
		if v.bail && len(errorMaps) > 0 {
			break
		}
	}
	if v.bail && len(errorMaps) > 0 {
		return newValidationError(gcode.CodeValidationFailed, resultSequenceRules, errorMaps)
	}

	// The following logic is the same as some of CheckMap but with sequence support.
	v.doCheckStructResolvedRules(ctx, doCheckStructResolvedRulesInput{
		CheckRules:          checkRules,
		InputParamMap:       inputParamMap,
		FieldToAliasNameMap: fieldToAliasNameMap,
		CustomMessage:       customMessage,
		CheckValueData:      checkValueData,
		ErrorMaps:           errorMaps,
	})
	if len(errorMaps) > 0 {
		return newValidationError(
			gcode.CodeValidationFailed,
			append(checkRules, resultSequenceRules...),
			errorMaps,
		)
	}
	return nil
}
