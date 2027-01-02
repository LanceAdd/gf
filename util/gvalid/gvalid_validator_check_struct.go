// Copyright GoFrame Author(https://goframe.org). All Rights Reserved.
//
// This Source Code Form is subject to the terms of the MIT License.
// If a copy of the MIT was not distributed with this file,
// You can obtain one at https://github.com/gogf/gf.

package gvalid

import (
	"context"
	"reflect"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/internal/empty"
	"github.com/gogf/gf/v2/os/gstructs"
	"github.com/gogf/gf/v2/util/gconv"
	"github.com/gogf/gf/v2/util/gmeta"
	"github.com/gogf/gf/v2/util/gutil"
)

func (v *Validator) doCheckStruct(ctx context.Context, object any) Error {
	// The cache-enabled path uses the cached type-level schema, see doCheckStructWithSchema.
	if v.cache {
		return v.doCheckStructWithSchema(ctx, object)
	}
	var (
		errorMaps           = make(map[string]map[string]error) // Returning error.
		fieldToAliasNameMap = make(map[string]string)           // Field names to alias name map.
		resultSequenceRules = make([]fieldRule, 0)
		isEmptyData         = empty.IsEmpty(v.data)
		isEmptyAssoc        = empty.IsEmpty(v.assoc)
	)
	fieldMap, err := gstructs.FieldMap(gstructs.FieldMapInput{
		Pointer:          object,
		PriorityTagArray: aliasNameTagPriority,
		RecursiveOption:  gstructs.RecursiveOptionEmbedded,
	})
	if err != nil {
		return newValidationErrorByStr(internalObjectErrRuleName, err)
	}

	// It here must use gstructs.TagFields not gstructs.FieldMap to ensure error sequence.
	tagFields, err := gstructs.TagFields(object, structTagPriority)
	if err != nil {
		return newValidationErrorByStr(internalObjectErrRuleName, err)
	}
	// If there's no struct tag and validation rules, it does nothing and returns quickly.
	if len(tagFields) == 0 && v.messages == nil && isEmptyData && isEmptyAssoc {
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
	if len(tagFields) == 0 && len(checkRules) == 0 && isEmptyData && isEmptyAssoc {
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
		for nameOrTag, field := range fieldMap {
			inputParamMap[nameOrTag] = field.Value.Interface()
			if nameOrTag != field.Name() {
				inputParamMap[field.Name()] = field.Value.Interface()
			}
		}
	}

	// Merge the custom validation rules with rules in struct tag.
	// The custom rules has the most high priority that can overwrite the struct tag rules.
	for _, field := range tagFields {
		var (
			isMeta          bool
			fieldName       = field.Name()                    // Attribute name.
			name, rule, msg = v.parseTagValue(field.TagValue) // The `name` is different from `attribute alias`, which is used for validation only.
		)
		if len(name) == 0 {
			if value, ok := fieldToAliasNameMap[fieldName]; ok {
				// It uses alias name of the attribute if its alias name tag exists.
				name = value
			} else {
				// It or else uses the attribute name directly.
				name = field.TagPriorityName()
			}
		} else {
			// It uses the alias name from validation rule.
			fieldToAliasNameMap[fieldName] = name
		}
		// It here extends the params map using alias names.
		// Note that the variable `name` might be alias name or attribute name.
		if _, ok := inputParamMap[name]; !ok {
			if !v.useAssocInsteadOfObjectAttributes {
				inputParamMap[name] = field.Value.Interface()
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
				if fieldValue := field.Value.Interface(); fieldValue != nil {
					_, isMeta = fieldValue.(gmeta.Meta)
				}
				checkRules = append(checkRules, fieldRule{
					Name:      name,
					Rule:      rule,
					IsMeta:    isMeta,
					FieldKind: field.OriginalKind(),
					FieldType: field.Type(),
				})
			}
		} else {
			// The input rules can overwrite the rules in struct tag.
			continue
		}

		addCustomMessageFromTagValue(customMessage, name, rule, msg)
	}

	v.mergeStructCustomMessages(customMessage, fieldToAliasNameMap)

	// Temporary variable for value.
	var value any

	// It checks the struct recursively if its attribute is a struct/struct slice.
	for _, field := range fieldMap {
		// No validation interface implements check.
		if _, ok := field.Value.Interface().(iNoValidation); ok {
			continue
		}
		// No validation field tag check.
		if _, ok := field.TagLookup(noValidationTagName); ok {
			continue
		}
		if field.IsEmbedded() {
			// The attributes of embedded struct are considered as direct attributes of its parent struct.
			if err = v.doCheckStruct(ctx, field.Value); err != nil {
				// It merges the errors into single error map.
				for k, m := range err.(*validationError).errors {
					errorMaps[k] = m
				}
			}
		} else {
			// The `field.TagValue` is the alias name of field.Name().
			// Eg, value from struct tag `p`.
			if field.TagValue != "" {
				fieldToAliasNameMap[field.Name()] = field.TagValue
			}
			switch field.OriginalKind() {
			case reflect.Map, reflect.Struct, reflect.Slice, reflect.Array:
				// Recursively check attribute slice/map.
				value = getPossibleValueFromMap(
					inputParamMap, field.Name(), fieldToAliasNameMap[field.Name()],
				)
				if empty.IsNil(value) {
					switch field.Kind() {
					case reflect.Map, reflect.Pointer, reflect.Slice, reflect.Array:
						// Nothing to do.
						continue
					default:
					}
				}
				v.doCheckValueRecursively(ctx, doCheckValueRecursivelyInput{
					Value:               value,
					Kind:                field.OriginalKind(),
					Type:                field.Type().Type,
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

// parseStructRules parses the custom validation rules into the resolved field rules,
// the name to rule map and the custom message map. The caller initializes the maps,
// so that they stay on the stack as in the non-cached path.
func (v *Validator) parseStructRules(
	rules any,
	checkRules *[]fieldRule,
	nameToRuleMap *map[string]string,
	customMessage CustomMsg,
) {
	switch assertValue := rules.(type) {
	// Sequence tag: []sequence tag
	// Sequence has order for error results.
	case []string:
		for _, tag := range assertValue {
			name, rule, msg := v.parseTagValue(tag)
			if len(name) == 0 {
				continue
			}
			addCustomMessageFromTagValue(customMessage, name, rule, msg)
			(*nameToRuleMap)[name] = rule
			*checkRules = append(*checkRules, fieldRule{
				Name: name,
				Rule: rule,
			})
		}

	// Map type rules does not support sequence.
	// Format: map[key]rule
	case map[string]string:
		*nameToRuleMap = assertValue
		for name, rule := range assertValue {
			*checkRules = append(*checkRules, fieldRule{
				Name: name,
				Rule: rule,
			})
		}
	}
}

// addCustomMessageFromTagValue parses the custom message part of one validation tag value
// into the custom message map. It does nothing if msg is empty.
func addCustomMessageFromTagValue(customMessage CustomMsg, name, rule, msg string) {
	if len(msg) == 0 {
		return
	}
	var (
		msgArray  = strings.Split(msg, "|")
		ruleArray = strings.Split(rule, "|")
	)
	for k, ruleKey := range ruleArray {
		// If length of custom messages is lesser than length of rules,
		// the rest rules use the default error messages.
		if len(msgArray) <= k {
			continue
		}
		if len(msgArray[k]) == 0 {
			continue
		}
		ruleName, _, _ := strings.Cut(ruleKey, ":")
		if _, ok := customMessage[name]; !ok {
			customMessage[name] = make(map[string]string)
		}
		customMessage[name].(map[string]string)[strings.TrimSpace(ruleName)] = strings.TrimSpace(msgArray[k])
	}
}

// mergeStructCustomMessages merges the custom error messages from v.messages,
// which have the most priority than `rules` and struct tag.
func (v *Validator) mergeStructCustomMessages(customMessage CustomMsg, fieldToAliasNameMap map[string]string) {
	msg, ok := v.messages.(CustomMsg)
	if !ok || len(msg) == 0 {
		return
	}
	for k, msgName := range msg {
		if aliasName, ok := fieldToAliasNameMap[k]; ok {
			// Overwrite the key of field name.
			customMessage[aliasName] = msgName
		} else {
			customMessage[k] = msgName
		}
	}
}

// doCheckStructResolvedRulesInput is the input of doCheckStructResolvedRules.
type doCheckStructResolvedRulesInput struct {
	CheckRules          []fieldRule                 // Resolved field rules to be validated.
	InputParamMap       map[string]any              // Input parameters map for value retrieving.
	FieldToAliasNameMap map[string]string           // Field names to alias names map.
	CustomMessage       CustomMsg                   // Custom rule error message map.
	CheckValueData      any                         // Ready to be validated data.
	ErrorMaps           map[string]map[string]error // Validation errors to be merged into.
}

// doCheckStructResolvedRules validates each resolved field rule against the input parameter map
// and merges the validation errors into ErrorMaps.
func (v *Validator) doCheckStructResolvedRules(ctx context.Context, in doCheckStructResolvedRulesInput) {
	// Temporary variable for value.
	var value any
	for _, checkRuleItem := range in.CheckRules {
		// it ignores Meta object.
		if !checkRuleItem.IsMeta {
			value = getPossibleValueFromMap(
				in.InputParamMap, checkRuleItem.Name, in.FieldToAliasNameMap[checkRuleItem.Name],
			)
		}
		// Empty json string checks according to mapping field kind.
		if value != nil {
			switch checkRuleItem.FieldKind {
			case reflect.Struct, reflect.Map:
				// empty struct or map.
				if gconv.String(value) == emptyJsonObjectStr {
					value = nil
				}
			case reflect.Slice, reflect.Array:
				// empty slice.
				if gconv.String(value) == emptyJsonArrayStr {
					value = []any{}
				}
			default:
			}
		}
		// It checks each rule and its value in loop.
		if validatedError := v.doCheckValue(ctx, doCheckValueInput{
			Name:      checkRuleItem.Name,
			Value:     value,
			ValueType: checkRuleItem.FieldType,
			Rule:      checkRuleItem.Rule,
			Messages:  in.CustomMessage[checkRuleItem.Name],
			DataRaw:   in.CheckValueData,
			DataMap:   in.InputParamMap,
		}); validatedError != nil {
			_, errorItem := validatedError.FirstItem()
			// ============================================================
			// Only in map and struct validations:
			// If value is nil or empty string and has no required* rules,
			// it clears the error message.
			// ============================================================
			if !checkRuleItem.IsMeta && (value == nil || gconv.String(value) == "") {
				required := false
				// rule => error
				for ruleKey := range errorItem {
					// it checks whether current rule is kind of required rule.
					if required = v.checkRuleRequired(ruleKey); required {
						break
					}
				}
				if !required {
					continue
				}
			}
			if _, ok := in.ErrorMaps[checkRuleItem.Name]; !ok {
				in.ErrorMaps[checkRuleItem.Name] = make(map[string]error)
			}
			for ruleKey, errorItemMsgMap := range errorItem {
				in.ErrorMaps[checkRuleItem.Name][ruleKey] = errorItemMsgMap
			}
			// Bail feature.
			if v.bail {
				break
			}
		}
	}
}

func getPossibleValueFromMap(inputParamMap map[string]any, fieldName, aliasName string) (value any) {
	_, value = gutil.MapPossibleItemByKey(inputParamMap, fieldName)
	if value == nil && aliasName != "" {
		_, value = gutil.MapPossibleItemByKey(inputParamMap, aliasName)
	}
	return
}
